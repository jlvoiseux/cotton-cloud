// Package app assembles Cotton Cloud: the store, the reconcilers and the AWS
// facade behind one HTTP server.
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/autoscaler"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/ec2"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/ecr"
	awseks "github.com/jlvoiseux/cotton-cloud/internal/aws/eks"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/elasticache"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/iam"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/rds"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/route53"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/s3control"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/ssm"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/sts"
	"github.com/jlvoiseux/cotton-cloud/internal/console"
	"github.com/jlvoiseux/cotton-cloud/internal/dns"
	"github.com/jlvoiseux/cotton-cloud/internal/eks"
	"github.com/jlvoiseux/cotton-cloud/internal/environments"
	"github.com/jlvoiseux/cotton-cloud/internal/headlamp"
	"github.com/jlvoiseux/cotton-cloud/internal/metrics"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/observability"
	"github.com/jlvoiseux/cotton-cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/registry"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/s3proxy"
	"github.com/jlvoiseux/cotton-cloud/internal/server"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
	"github.com/jlvoiseux/cotton-cloud/internal/usage"
	"github.com/jlvoiseux/cotton-cloud/internal/vpc"
)

type App struct {
	registry *registry.Client
	// DNS answers for the Route 53 zones.
	DNS *dns.Responder
	// Autoscalers serve the cluster autoscaler's provider, per cluster.
	Autoscalers *autoscaler.Listeners

	Config  Config
	Store   *store.Store
	Manager *reconcile.Manager
	Facade  *aws.Facade
	Server  *server.Server
	S3Proxy *server.Server
	Console *server.Server // nil when off
	// HeadlampProxy serves Headlamp on the Mac; nil when it is off.
	HeadlampProxy *server.Server
	Webhooks      *server.Server // admission webhooks, over TLS
	Docker        runtime.Docker
	Clusters      runtime.Clusters
	Regional      *regional.Set
	Stack         *observability.Stack
	headlamp      *headlamp.Headlamp // nil when off

	Usage   *usage.Sampler
	Orphans *usage.Orphans

	clusterReconciler *eks.ClusterReconciler
	addonReconciler   *eks.AddonReconciler
	webhookCA         []byte
	podIdentity       atomic.Pointer[eks.PodIdentityConfig]
	// VM is the Docker VM's capacity, read at startup.
	VM runtime.VM

	// unlock releases the data directory's lock.
	unlock func()
	// background are the loops Run starts; Run waits for them before
	// closing the store.
	background sync.WaitGroup
	// buckets caches bucketSizes.
	buckets struct {
		at    time.Time
		sizes map[string]int64
	}
}

// vmCPUs bounds CPU quotas: the VM's CPUs, or none when unknown.
func (a *App) vmCPUs() float64 { return float64(a.VM.CPUs) }

// New opens the store, connects to Docker and builds every component,
// without starting them.
// It holds the data directory's lock until Run returns: one instance
// per data directory, and no reset under a running one.
func New(cfg Config) (a *App, err error) {
	unlock, err := lockDataDir(cfg.DataDir)
	if err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			unlock()
		}
	}()
	docker, err := runtime.NewDocker()
	if err != nil {
		return nil, err
	}
	clusters, err := runtime.NewClusters(docker)
	if err != nil {
		return nil, err
	}
	if cfg.SeedDir == "" {
		cfg.SeedDir = filepath.Join(cfg.DataDir, "seeds")
	}
	if err := os.MkdirAll(cfg.SeedDir, 0o700); err != nil {
		return nil, fmt.Errorf("seed directory: %w", err)
	}
	token, err := server.LoadOrCreateToken(cfg.DataDir)
	if err != nil {
		return nil, fmt.Errorf("operator token: %w", err)
	}
	st, err := store.Open(filepath.Join(cfg.DataDir, "state.db"))
	if err != nil {
		return nil, fmt.Errorf("open store: %w", err)
	}
	id := aws.Identity{AccountID: cfg.AccountID, Region: cfg.Region, Partition: "aws"}

	a = &App{
		unlock:   unlock,
		Config:   cfg,
		Store:    st,
		Manager:  reconcile.NewManager(st, reconcile.Options{}),
		Facade:   aws.NewFacade(),
		Docker:   docker,
		Clusters: clusters,
		Regional: regionalServices(cfg),
		Stack:    observabilityStack(cfg),
	}
	if vm, err := docker.VM(context.Background()); err == nil {
		a.VM = vm
	} else {
		slog.Warn("read the Docker VM's size", "error", err)
	}
	a.newUsage()
	a.clusterReconciler = &eks.ClusterReconciler{Instance: cfg.Instance, Store: st, Clusters: a.Clusters, Registries: a.registriesConfig,
		Docker: docker, VolumesDir: cfg.VolumesDir, ServerMemory: cfg.ServerMemory}
	a.Manager.Register(regional.Kind, &regional.Reconciler{Set: a.Regional, Docker: docker})
	isolation := &vpc.Isolation{Instance: cfg.Instance, Docker: docker}
	a.Manager.Register(model.KindVPC, &vpc.Reconciler{Instance: cfg.Instance, Docker: docker, Regional: a.Regional, Isolation: isolation})
	a.Manager.Register(model.KindVPCPeering, &vpc.PeeringReconciler{Instance: cfg.Instance, Docker: docker, Isolation: isolation})
	a.Manager.Register(model.KindEKSCluster, a.clusterReconciler)
	a.registerDatabases()
	a.registerSnapshots()
	a.addonReconciler = &eks.AddonReconciler{Instance: cfg.Instance, Store: st, Clusters: a.Clusters, Observability: cfg.Observability}
	a.Manager.Register(model.KindEKSAddon, a.addonReconciler)
	a.Manager.Register(model.KindEKSNodegroup, &eks.NodegroupReconciler{Instance: cfg.Instance, Store: st, Clusters: a.Clusters,
		MemoryScale: cfg.MemoryScale, VolumesDir: cfg.VolumesDir, MaxCPUs: a.vmCPUs})

	// Clusters call the token webhook, the pod identity credentials and
	// the metrics without credentials; the endpoints only the cotton CLI
	// uses need the operator token, as every container can reach the API.
	operator := func(pattern string, h http.Handler) {
		a.Facade.HandleInternal(pattern, server.RequireToken(token, h))
	}
	a.Facade.AddQuery(sts.New(id))
	a.Facade.AddQuery(ec2.New(id, st))
	a.Facade.AddQuery(iam.New(id, st))
	a.Facade.AddQuery(rds.New(id, st))
	a.Facade.AddQuery(elasticache.New(id, st))
	a.Facade.AddRest(awseks.New(id, st))
	reg := registry.New(func() string {
		ep, _ := regional.Endpoint(a.Store, "ecr")
		return ep.HostEndpoint
	})
	a.registry = reg
	a.Facade.HandleInternal("GET "+registry.CheckPath+"/v2/{path...}", reg.CheckPush(ecr.Immutable(st)))
	a.Facade.AddJSON(ecr.New(id, st, reg, a.registryHost))
	a.Facade.AddJSON(ssm.New(id, st))
	a.Facade.AddRest(route53.New(id, st))
	a.DNS = &dns.Responder{Store: st, Addr: fmt.Sprintf("127.0.0.1:%d", cfg.DNSPort)}
	operator("GET /_cotton/dns", a.dnsHandler())
	a.Autoscalers = &autoscaler.Listeners{Instance: cfg.Instance, Store: st}
	a.Facade.HandleInternal("POST /_cotton/eks/authenticate", eks.WebhookHandler(cfg.AccountID))
	a.Facade.HandleInternal("GET /_cotton/eks/pod-identity/{cluster}/credentials", eks.PodIdentityCredentials(cfg.Instance, id, st, a.Clusters))
	tlsConfig, ca, err := server.SelfSigned(filepath.Join(cfg.DataDir, "webhook"), []string{"host.k3d.internal", "host.docker.internal", "localhost", "127.0.0.1"})
	if err != nil {
		return nil, fmt.Errorf("webhook certificate: %w", err)
	}
	a.webhookCA = ca
	a.Webhooks = server.NewTLS(fmt.Sprintf("127.0.0.1:%d", cfg.WebhookPort), server.Local(eks.PodIdentityWebhook(st, a.podIdentity.Load)), tlsConfig)
	a.Facade.SetS3Control(s3control.New(st))
	operator("GET /_cotton/endpoints", http.HandlerFunc(a.serveEndpoints))
	a.Facade.HandleInternal("GET /_cotton/metrics", metrics.Handler())
	envs := environments.Handler(st, a.Manager.Resync)
	operator("GET /_cotton/environments", envs)
	snapshots := a.snapshotsHandler()
	operator("GET /_cotton/snapshots/{kind}/{id}/dump", snapshots)
	operator("PUT /_cotton/snapshots/{kind}/{id}", snapshots)
	usageAPI := a.usageHandler()
	operator("GET /_cotton/usage", usageAPI)
	operator("PUT /_cotton/budget/{line}", usageAPI)
	operator("POST /_cotton/environments/{env}/stop", envs)
	operator("POST /_cotton/environments/{env}/start", envs)
	a.Server = server.New(cfg.Listen, server.Local(a.Facade))
	a.S3Proxy = server.New(fmt.Sprintf("127.0.0.1:%d", cfg.S3Port), server.Local(s3proxy.New(func() string {
		st, _ := regional.Endpoint(a.Store, "s3")
		return st.HostEndpoint
	}, s3control.BucketTags{Store: st}, &s3proxy.Configs{Store: st}, func() string {
		st, _ := regional.Endpoint(a.Store, "s3")
		return st.Extra["filer"]
	})))
	if a.headlamp = headlampService(cfg); a.headlamp != nil {
		a.Regional.Services["headlamp"] = a.headlamp.Service()
		a.HeadlampProxy = server.New(fmt.Sprintf("127.0.0.1:%d", cfg.HeadlampPort), server.Local(headlamp.Proxy(func() (string, bool) {
			ep, ok := regional.Endpoint(a.Store, "headlamp")
			return ep.HostEndpoint, ok
		})))
	}
	if cfg.ConsolePort >= 0 {
		c, err := console.New(console.Deps{
			Instance: cfg.Instance, Region: cfg.Region, Store: st,
			APIURL:        func() string { return "http://127.0.0.1:" + portOf(a.Server.Addr()) },
			S3URL:         func() string { return "http://127.0.0.1:" + portOf(a.S3Proxy.Addr()) },
			HeadlampURL:   a.headlampURL,
			Observability: cfg.Observability,
			Usage:         a.Usage, Orphans: a.Orphans,
			SetEnvironment: func(env string, stopped bool) error {
				if err := environments.Set(st, env, stopped); err != nil {
					return err
				}
				a.Manager.Resync()
				return nil
			},
		})
		if err != nil {
			return nil, fmt.Errorf("console: %w", err)
		}
		a.Console = server.New(fmt.Sprintf("127.0.0.1:%d", cfg.ConsolePort), server.Local(c))
	}
	return a, nil
}

// Run serves the API and reconciles until ctx is cancelled. It closes the
// store and releases the data directory when it returns.
func (a *App) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer func() {
		cancel()
		a.background.Wait()
		a.Store.Close()
		a.unlock()
	}()
	defer a.shutdown()
	if err := a.S3Proxy.Start(); err != nil {
		return err
	}
	// Set before the API serves a request that reads it.
	a.Facade.S3Endpoint = "http://localhost:" + portOf(a.S3Proxy.Addr())
	if err := a.Server.Start(); err != nil {
		return err
	}
	if a.Console != nil {
		if err := a.Console.Start(); err != nil {
			return err
		}
	}
	if err := a.Webhooks.Start(); err != nil {
		return err
	}
	if a.HeadlampProxy != nil {
		if err := a.HeadlampProxy.Start(); err != nil {
			return err
		}
		// The kubeconfig is mounted: it must exist before the container.
		if err := a.headlamp.Sync(a.Store); err != nil {
			return fmt.Errorf("headlamp kubeconfig: %w", err)
		}
		a.every(ctx, 5*time.Second, func(context.Context) {
			if err := a.headlamp.Sync(a.Store); err != nil {
				slog.Warn("headlamp kubeconfig", "error", err)
			}
		})
	}
	if err := a.DNS.Start(); err != nil {
		return err
	}
	if a.Config.Observability {
		// Prometheus scrapes the API on its actual port.
		hash, err := a.Stack.WriteConfig(portOf(a.Server.Addr()))
		if err != nil {
			return fmt.Errorf("observability config: %w", err)
		}
		for name, svc := range a.Stack.Services(hash) {
			a.Regional.Services[name] = svc
		}
		a.every(ctx, 5*time.Second, func(context.Context) { a.Stack.SyncTargets(a.Store) })
	}
	front, err := registryFront(a.Config, portOf(a.Server.Addr()))
	if err != nil {
		return fmt.Errorf("registry front: %w", err)
	}
	a.Regional.Services[front.Name] = front
	if front, err = s3Front(a.Config); err != nil {
		return fmt.Errorf("S3 front: %w", err)
	}
	a.Regional.Services[front.Name] = front
	if err := a.Regional.Ensure(a.Store); err != nil {
		return err
	}
	// Cluster nodes reach the API on the host through host.k3d.internal,
	// which k3d maps to the host on every platform.
	a.clusterReconciler.WebhookURL = "http://host.k3d.internal:" + portOf(a.Server.Addr()) + "/_cotton/eks/authenticate"
	podIdentity := &eks.PodIdentityConfig{
		WebhookURL: "https://host.k3d.internal:" + portOf(a.Webhooks.Addr()),
		CABundle:   a.webhookCA,
		APIURL:     "http://host.k3d.internal:" + portOf(a.Server.Addr()),
		Region:     a.Config.Region,
		S3URL:      fmt.Sprintf("http://%s:%d", s3Hostname, s3Port),
	}
	a.podIdentity.Store(podIdentity)
	a.addonReconciler.PodIdentity = podIdentity

	warned := false
	a.every(ctx, 2*time.Minute, func(ctx context.Context) {
		a.Usage.Sample(ctx)
		if !warned {
			for _, w := range a.Usage.Report().Warnings {
				slog.Warn(w)
			}
			warned = true
		}
	})
	id := aws.Identity{AccountID: a.Config.AccountID, Region: a.Config.Region, Partition: "aws"}
	a.every(ctx, time.Hour, func(context.Context) { AutomatedSnapshots(a.Store, id, time.Now()) })
	a.every(ctx, 15*time.Second, a.syncCoreDNS)
	a.every(ctx, 5*time.Second, func(ctx context.Context) {
		if err := environments.Measure(a.Store, a.Manager.Handles, func(cluster string) bool { return a.workloadsReady(ctx, cluster) }, time.Now()); err != nil {
			slog.Warn("record bring-up", "error", err)
		}
	})
	a.spawn(func() { a.runRetention(ctx) })
	a.spawn(func() { a.runAutoscalerSync(ctx) })
	a.spawn(func() { a.Manager.Run(ctx) })

	log := []any{"api", "http://" + a.Server.Addr(), "dns", a.DNS.Addr, "data", a.Config.DataDir}
	if a.Console != nil {
		log = append(log, "console", "http://"+a.Console.Addr())
	}
	if u := a.headlampURL(); u != "" {
		log = append(log, "headlamp", u)
	}
	slog.Info("cotton cloud ready", log...)
	<-ctx.Done()
	return nil
}

// shutdown stops the servers, which may not all have started.
func (a *App) shutdown() {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	a.Server.Shutdown(ctx)
	a.S3Proxy.Shutdown(ctx)
	a.Webhooks.Shutdown(ctx)
	a.DNS.Shutdown(ctx)
	if a.Console != nil {
		a.Console.Shutdown(ctx)
	}
	if a.HeadlampProxy != nil {
		a.HeadlampProxy.Shutdown(ctx)
	}
}

// headlampURL is Headlamp on the Mac, "" when it is off.
func (a *App) headlampURL() string {
	if a.HeadlampProxy == nil {
		return ""
	}
	return "http://127.0.0.1:" + portOf(a.HeadlampProxy.Addr())
}

// workloadsReady reports whether a cluster answers and every workload in it
// is ready.
func (a *App) workloadsReady(ctx context.Context, cluster string) bool {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	kube, err := a.Clusters.Kube(ctx, model.K3dClusterName(a.Config.Instance, cluster))
	if err != nil {
		return false
	}
	ready, err := environments.WorkloadsReady(ctx, kube)
	return err == nil && ready
}

// spawn runs fn in the background; Run waits for it before it returns.
func (a *App) spawn(fn func()) {
	a.background.Add(1)
	go func() {
		defer a.background.Done()
		fn()
	}()
}

// every runs fn now, then every interval until ctx is done.
func (a *App) every(ctx context.Context, interval time.Duration, fn func(context.Context)) {
	a.spawn(func() {
		t := time.NewTicker(interval)
		defer t.Stop()
		for {
			fn(ctx)
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
}

// Endpoints is what /_cotton/endpoints reports: where things are, from the
// Mac (Host) and from containers and pods on a VPC network (Network).
type Endpoints struct {
	API      Endpoint            `json:"api"`
	Console  string              `json:"console,omitempty"`
	Services map[string]Endpoint `json:"services"`
	// Databases are keyed "<kind>/<id>" (rds-instance/mydb).
	Databases map[string]Endpoint `json:"databases"`
}

type Endpoint struct {
	Host    string `json:"host"`
	Network string `json:"network,omitempty"`
	Ready   bool   `json:"ready"`
}

// Endpoints reports where everything is.
func (a *App) Endpoints() Endpoints {
	e := Endpoints{
		API:       Endpoint{Host: "http://" + a.Server.Addr(), Network: "http://host.docker.internal:" + portOf(a.Server.Addr()), Ready: true},
		Services:  map[string]Endpoint{},
		Databases: a.databaseEndpoints(),
	}
	if a.Console != nil {
		e.Console = "http://" + a.Console.Addr()
	}
	for _, name := range a.Regional.Names() {
		st, ok := regional.Endpoint(a.Store, name)
		e.Services[name] = Endpoint{Host: st.HostEndpoint, Network: st.NetworkEndpoint, Ready: ok}
	}
	if s3, ok := e.Services["s3"]; ok {
		// The store's own address is for the proxy and the front only.
		s3.Host = "http://localhost:" + portOf(a.S3Proxy.Addr())
		front, ready := regional.Endpoint(a.Store, "s3-front")
		s3.Network, s3.Ready = front.NetworkEndpoint, s3.Ready && ready
		e.Services["s3"] = s3
	}
	// The Mac goes through Headlamp's proxy, not the container's port.
	if hl, ok := e.Services["headlamp"]; ok {
		hl.Host = a.headlampURL()
		e.Services["headlamp"] = hl
	}
	return e
}

func (a *App) serveEndpoints(w http.ResponseWriter, r *http.Request) {
	server.WriteJSON(w, a.Endpoints())
}

func portOf(addr string) string {
	for i := len(addr) - 1; i >= 0; i-- {
		if addr[i] == ':' {
			return addr[i+1:]
		}
	}
	return addr
}

// registryHost is the registry as repository URIs name it: 127.0.0.1 and
// its port on the Mac. Not localhost: Docker resolves it to ::1, where the
// port is not published. 127.0.0.0/8 is an insecure registry to Docker by
// default, so pushes need no TLS. "" until the registry is up, when its
// port is picked at random.
func (a *App) registryHost() string {
	if ep, ok := regional.Endpoint(a.Store, "ecr-front"); ok {
		return "127.0.0.1:" + registry.Port(ep.HostEndpoint)
	}
	if a.Config.RegistryPort != 0 {
		return fmt.Sprintf("127.0.0.1:%d", a.Config.RegistryPort)
	}
	return ""
}

// registriesConfig is the k3s registries.yaml of every cluster: images
// named after the registry on the Mac, or after the account's ECR
// hostname, are pulled from the registry on the VPC network. False until
// the registry is up.
func (a *App) registriesConfig() (string, bool) {
	host := a.registryHost()
	if _, ok := regional.Endpoint(a.Store, "ecr-front"); !ok || host == "" {
		return "", false
	}
	endpoint := fmt.Sprintf("http://%s:5000", registryHostname)
	ecrHost := fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com", a.Config.AccountID, a.Config.Region)
	conf := fmt.Sprintf("mirrors:\n  %q:\n    endpoint:\n      - %q\n  %q:\n    endpoint:\n      - %q\n",
		host, endpoint, ecrHost, endpoint)
	// Public registries go through their cache when it runs; containerd
	// falls back to the upstream when the cache does not answer.
	for _, m := range mirrors {
		if _, ok := a.Regional.Services[m.service()]; ok {
			conf += fmt.Sprintf("  %q:\n    endpoint:\n      - %q\n", m.Registry, "http://"+m.hostname()+":5000")
		}
	}
	return conf, true
}
