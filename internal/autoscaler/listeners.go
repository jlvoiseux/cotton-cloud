package autoscaler

import (
	"fmt"
	"log/slog"
	"net"
	"strconv"
	"sync"

	"google.golang.org/grpc"

	"github.com/jlvoiseux/cotton-cloud/internal/autoscaler/protos"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// KindEndpoint records a cluster's listener port, so it stays the same
// across restarts and the autoscaler's config with it. Its status records
// what the cluster's autoscaler was last deployed with: a record with
// no cluster autoscaled any more means a deployment to remove, even after
// a restart.
const KindEndpoint = "autoscaler-endpoint"

// host is where the listeners listen: the Mac's loopback, which clusters
// reach as host.k3d.internal.
const host = "127.0.0.1"

type endpointSpec struct {
	Port int `json:"port"`
}

type endpointStatus struct {
	Applied string `json:"appliedHash,omitempty"`
}

// Listeners runs one gRPC server per cluster.
type Listeners struct {
	Instance string
	Store    *store.Store

	mu      sync.Mutex
	servers map[string]*running
}

type running struct {
	srv  *grpc.Server
	port int
}

// Ensure serves a cluster and returns its port.
func (l *Listeners) Ensure(cluster string) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if r, ok := l.servers[cluster]; ok {
		return r.port, nil
	}
	if l.servers == nil {
		l.servers = map[string]*running{}
	}
	var spec endpointSpec
	o, err := l.Store.Get(KindEndpoint, cluster)
	if err == nil {
		o.DecodeSpec(&spec)
	}
	lis, lerr := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(spec.Port)))
	if lerr != nil && spec.Port != 0 {
		slog.Warn("autoscaler port taken, picking another", "cluster", cluster, "port", spec.Port, "error", lerr)
		lis, lerr = net.Listen("tcp", net.JoinHostPort(host, "0"))
	}
	if lerr != nil {
		return 0, fmt.Errorf("autoscaler listener: %w", lerr)
	}
	port := lis.Addr().(*net.TCPAddr).Port
	if port != spec.Port {
		spec.Port = port
		if o == nil {
			_, err = l.Store.Create(KindEndpoint, cluster, "", spec, nil)
			if err == nil {
				l.Store.UpdateStatus(KindEndpoint, cluster, store.StatusUpdate{Phase: store.PhaseActive})
			}
		} else {
			err = l.Store.UpdateSpec(KindEndpoint, cluster, spec)
		}
		if err != nil {
			lis.Close()
			return 0, err
		}
	}
	srv := grpc.NewServer()
	protos.RegisterCloudProviderServer(srv, &Server{Instance: l.Instance, Cluster: cluster, Store: l.Store})
	go srv.Serve(lis)
	l.servers[cluster] = &running{srv: srv, port: port}
	slog.Info("autoscaler provider listening", "cluster", cluster, "port", port)
	return port, nil
}

// Applied returns the hash of what the cluster's autoscaler was last
// deployed with ("" for none yet), and false when the cluster has no
// endpoint.
func (l *Listeners) Applied(cluster string) (string, bool) {
	o, err := l.Store.Get(KindEndpoint, cluster)
	if err != nil {
		return "", false
	}
	var st endpointStatus
	o.DecodeStatus(&st)
	return st.Applied, true
}

// SetApplied records what the cluster's autoscaler was deployed with.
func (l *Listeners) SetApplied(cluster, hash string) error {
	return l.Store.UpdateStatus(KindEndpoint, cluster, store.StatusUpdate{Phase: store.PhaseActive, Status: endpointStatus{Applied: hash}})
}

// Stop stops a cluster's server and forgets its endpoint.
func (l *Listeners) Stop(cluster string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.stop(cluster)
}

func (l *Listeners) stop(cluster string) {
	if r, ok := l.servers[cluster]; ok {
		r.srv.Stop()
		delete(l.servers, cluster)
	}
	if _, err := l.Store.Get(KindEndpoint, cluster); err == nil {
		l.Store.Remove(KindEndpoint, cluster)
	}
}

// Prune stops serving, and forgets, every cluster live reports gone: its
// listener and its endpoint, including endpoints left by an earlier run.
func (l *Listeners) Prune(live func(cluster string) bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for c := range l.servers {
		if !live(c) {
			l.stop(c)
		}
	}
	records, err := l.Store.List(KindEndpoint)
	if err != nil {
		slog.Warn("list autoscaler endpoints", "error", err)
		return
	}
	for _, o := range records {
		if !live(o.ID) {
			l.stop(o.ID)
		}
	}
}

// Shutdown stops every server.
func (l *Listeners) Shutdown() {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, r := range l.servers {
		r.srv.Stop()
	}
	l.servers = nil
}
