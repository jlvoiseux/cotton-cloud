package runtime

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	cerrdefs "github.com/containerd/errdefs"
	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/network"
	"github.com/docker/docker/client"
	"github.com/docker/go-connections/nat"
	"github.com/k3d-io/k3d/v5/pkg/actions"
	k3dclient "github.com/k3d-io/k3d/v5/pkg/client"
	k3dconfig "github.com/k3d-io/k3d/v5/pkg/config"
	cfgtypes "github.com/k3d-io/k3d/v5/pkg/config/types"
	conf "github.com/k3d-io/k3d/v5/pkg/config/v1alpha5"
	k3dlog "github.com/k3d-io/k3d/v5/pkg/logger"
	"github.com/k3d-io/k3d/v5/pkg/runtimes"
	"github.com/k3d-io/k3d/v5/pkg/runtimes/docker"
	k3d "github.com/k3d-io/k3d/v5/pkg/types"
	"github.com/sirupsen/logrus"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/tools/clientcmd"
)

// ClusterSpec is a k3s cluster: one server node, no k3d load balancer, on
// an existing Docker network (its VPC).
type ClusterSpec struct {
	Name    string
	Image   string
	Network string
	// Hostname is the server node's DNS name on Network, besides its own.
	Hostname string
	Labels   map[string]string // Docker labels on every node
	// ServerArgs are extra k3s server flags.
	ServerArgs []string
	// Files are written into the server node before k3s starts.
	Files []File
	// Registries is the k3s registries.yaml (mirrors), if any.
	Registries string
	// Volumes are mounted into the server ("volume:/path" or
	// "/host/path:/path"); agents get theirs in NodeSpec.
	Volumes []string
	// APIPort is the Kubernetes API's port on the Mac.
	APIPort int
	// ServerMemory caps the server node ("2g"), "" for none. k3d gives the
	// node a matching /proc/meminfo, so the kubelet sees the cap.
	ServerMemory string
}

type File struct {
	Path    string
	Content []byte
}

type ClusterInfo struct {
	Name    string
	Running bool // the server node is running
	// Incomplete is a cluster without a server node: what an interrupted
	// create leaves behind. It cannot be started, only deleted.
	Incomplete bool
	// Outdated is a server node of an older Cotton Cloud: see Upgrade.
	Outdated bool
	// Endpoint is the API server URL from the Mac (https://127.0.0.1:port).
	Endpoint string
	// CAData is the PEM of the cluster CA.
	CAData []byte
}

// NodeSpec is an agent node joining a cluster.
type NodeSpec struct {
	Name   string
	Image  string
	Labels map[string]string // Docker labels
	// KubeLabels and Taints are registered with the node by k3s.
	KubeLabels map[string]string
	Taints     []string // key=value:Effect
	Ports      []PortRange
	Memory     string // Docker memory limit (e.g. "4g"), "" for none
	// CPUs is a CPU quota in cores, 0 for none.
	CPUs float64
	// Volumes are mounted into the node, like ClusterSpec.Volumes.
	Volumes []string
	// KubeletArgs are extra kubelet flags (system-reserved=...).
	KubeletArgs []string
}

// PortRange publishes Count consecutive ports from HostStart to
// ContainerStart on the node, on the host's 127.0.0.1 like every
// published port.
type PortRange struct {
	HostStart      int
	ContainerStart int
	Count          int
	Protocol       string
}

// NodeInfo is an agent node. k3d reads back only its own labels, so
// Cotton Cloud's Docker labels are not reported: node names carry what a
// reconciler needs.
type NodeInfo struct {
	Name    string
	Running bool
	// Outdated is a node of an older Cotton Cloud, to be replaced.
	Outdated bool
}

type Clusters interface {
	// Get returns nil, nil when the cluster does not exist.
	Get(ctx context.Context, name string) (*ClusterInfo, error)
	Create(ctx context.Context, spec ClusterSpec) error
	Start(ctx context.Context, name string) error
	// Upgrade gives an outdated cluster a server node of the current setup,
	// with the same state, and leaves it stopped.
	Upgrade(ctx context.Context, name, hostname string) error
	// Stop stops every node of the cluster; Start brings them back with
	// their state.
	Stop(ctx context.Context, name string) error
	Delete(ctx context.Context, name string) error
	// List returns the names of the clusters whose Docker labels include
	// all of labels.
	List(ctx context.Context, labels map[string]string) ([]string, error)
	// Leftovers returns the incomplete clusters (no server node) whose
	// names start with prefix. Their helper containers do not carry our
	// labels, so List misses them.
	Leftovers(ctx context.Context, prefix string) ([]string, error)

	AddNode(ctx context.Context, cluster string, spec NodeSpec) error
	StartNode(ctx context.Context, name string) error
	DeleteNode(ctx context.Context, name string) error
	// Nodes lists a cluster's agent nodes whose Docker labels include all
	// of labels.
	Nodes(ctx context.Context, cluster string, labels map[string]string) ([]NodeInfo, error)

	// Kube returns an admin client for the cluster (k3s's own client
	// certificate, not the EKS token path).
	Kube(ctx context.Context, cluster string) (kubernetes.Interface, error)
}

type k3dClusters struct {
	rt     runtimes.Runtime
	docker client.APIClient
	// nodeOps serializes adding and removing nodes and gathering the
	// environment: k3d starts a shared "tools" container per cluster for
	// each, and concurrent calls race on it.
	nodeOps sync.Mutex
	hostIP  netip.Addr // host.docker.internal, once resolved (guarded by nodeOps)

	kubeMu sync.Mutex
	kubes  map[string]cachedKube // by cluster
}

// cachedKube is a cluster's client, valid while its endpoint and CA are.
type cachedKube struct {
	key    string // endpoint and CA
	client kubernetes.Interface
}

// NewClusters drives k3d through its Go library, on docker's daemon (from
// NewDocker).
func NewClusters(docker Docker) (Clusters, error) {
	d, ok := docker.(*dockerClient)
	if !ok || d.c == nil {
		return nil, fmt.Errorf("k3d needs a Docker client from NewDocker")
	}
	// k3d logs through logrus at info level; keep only its warnings.
	k3dlog.Log().SetLevel(logrus.WarnLevel)
	k3dlog.Log().SetOutput(io.Discard)
	k3dlog.Log().AddHook(&slogHook{})
	return &k3dClusters{rt: runtimes.Docker, docker: d.c}, nil
}

// cluster reads a k3d cluster, nil when it has no node. k3d's ClusterGet
// reports a Docker failure as a missing cluster: list the nodes first.
func (k *k3dClusters) cluster(ctx context.Context, name string) (*k3d.Cluster, error) {
	nodes, err := k.rt.GetNodesByLabel(ctx, map[string]string{k3d.LabelClusterName: name})
	if err != nil {
		return nil, fmt.Errorf("nodes of cluster %s: %w", name, err)
	}
	if len(nodes) == 0 {
		return nil, nil
	}
	cl, err := k3dclient.ClusterGet(ctx, k.rt, &k3d.Cluster{Name: name})
	if errors.Is(err, k3dclient.ClusterGetNoNodesFoundError) {
		return nil, nil // deleted in between
	}
	return cl, err
}

// forgetKube drops a cluster's cached client.
func (k *k3dClusters) forgetKube(name string) {
	k.kubeMu.Lock()
	defer k.kubeMu.Unlock()
	delete(k.kubes, name)
}

func (k *k3dClusters) Get(ctx context.Context, name string) (*ClusterInfo, error) {
	cl, err := k.cluster(ctx, name)
	if err != nil || cl == nil {
		return nil, err
	}
	old, err := k.outdated(ctx, name)
	if err != nil {
		return nil, err
	}
	info := &ClusterInfo{Name: name, Incomplete: true}
	for _, n := range cl.Nodes {
		if n.Role == k3d.ServerRole {
			info.Outdated = info.Outdated || old[n.Name]
			info.Running = n.State.Running
			info.Incomplete = false
		}
	}
	if !info.Running || info.Outdated {
		return info, nil
	}
	kc, err := k3dclient.KubeconfigGet(ctx, k.rt, cl)
	if err != nil {
		return nil, fmt.Errorf("kubeconfig of %s: %w", name, err)
	}
	for _, c := range kc.Clusters {
		info.Endpoint = c.Server
		info.CAData = c.CertificateAuthorityData
	}
	// A cluster recreated under the same name has a new CA: drop the
	// client of the old one.
	k.kubeMu.Lock()
	if c, ok := k.kubes[name]; ok && c.key != info.Endpoint+string(info.CAData) {
		delete(k.kubes, name)
	}
	k.kubeMu.Unlock()
	return info, nil
}

func (k *k3dClusters) Create(ctx context.Context, spec ClusterSpec) (err error) {
	k.forgetKube(spec.Name)
	sc := conf.SimpleConfig{
		TypeMeta:   cfgtypes.TypeMeta{Kind: "Simple", APIVersion: conf.ApiVersion},
		ObjectMeta: cfgtypes.ObjectMeta{Name: spec.Name},
		Servers:    1,
		Image:      spec.Image,
		Network:    spec.Network,
		// The API is for this Mac only.
		ExposeAPI: conf.SimpleExposureOpts{HostIP: "127.0.0.1", HostPort: strconv.Itoa(spec.APIPort)},
		Options: conf.SimpleConfigOptions{
			K3dOptions: conf.SimpleConfigOptionsK3d{Wait: true, Timeout: 4 * time.Minute, DisableLoadbalancer: true},
		},
		Registries: conf.SimpleConfigRegistries{Config: spec.Registries},
	}
	sc.Options.Runtime.ServersMemory = spec.ServerMemory
	for _, v := range spec.Volumes {
		sc.Volumes = append(sc.Volumes, conf.VolumeWithNodeFilters{Volume: v, NodeFilters: []string{"server:*"}})
	}
	for _, a := range spec.ServerArgs {
		sc.Options.K3sOptions.ExtraArgs = append(sc.Options.K3sOptions.ExtraArgs, conf.K3sArgWithNodeFilters{Arg: a, NodeFilters: []string{"server:*"}})
	}
	for key, v := range spec.Labels {
		sc.Options.Runtime.Labels = append(sc.Options.Runtime.Labels, conf.LabelWithNodeFilters{Label: key + "=" + v, NodeFilters: []string{"all"}})
	}
	cc, err := k3dconfig.TransformSimpleToClusterConfig(ctx, k.rt, sc, "")
	if err != nil {
		return fmt.Errorf("k3d config: %w", err)
	}
	cc, err = k3dconfig.ProcessClusterConfig(*cc)
	if err != nil {
		return fmt.Errorf("k3d config: %w", err)
	}
	for _, n := range cc.Cluster.Nodes {
		if n.Role != k3d.ServerRole {
			continue
		}
		// Collect garbage earlier: k3s idles at several hundred MiB, much of
		// it garbage, on every cluster.
		n.Env = append(n.Env, serverEnv)
		if n.RuntimeLabels == nil {
			n.RuntimeLabels = map[string]string{}
		}
		n.RuntimeLabels[labelNodeSetup] = NodeSetup
		for _, f := range append(spec.Files, kubeletConfig) {
			n.Files = append(n.Files, k3d.File{Content: f.Content, Destination: f.Path})
		}
	}
	if err := k3dconfig.ValidateClusterConfig(ctx, k.rt, *cc); err != nil {
		return fmt.Errorf("k3d config: %w", err)
	}
	slog.Info("creating k3d cluster", "cluster", spec.Name, "image", spec.Image, "network", spec.Network)
	defer func() {
		if err != nil {
			err = fmt.Errorf("create cluster %s: %w", spec.Name, err)
			// Half a cluster could not be told from a whole one.
			if derr := k.Delete(context.WithoutCancel(ctx), spec.Name); derr != nil {
				slog.Warn("removing a cluster that failed to start", "cluster", spec.Name, "error", derr)
			}
		}
	}()
	// k3d's ClusterRun, with the environment gathered by k.environment so
	// that host.k3d.internal reaches the Mac on every Docker engine.
	if err := k3dclient.ClusterPrep(ctx, k.rt, cc); err != nil {
		return err
	}
	env, err := k.environment(ctx, &cc.Cluster)
	if err != nil {
		return err
	}
	for _, n := range cc.Cluster.Nodes {
		n.ExtraHosts = extraHosts(env)
	}
	if err := k3dclient.ClusterCreate(ctx, k.rt, &cc.Cluster, &cc.ClusterCreateOpts); err != nil {
		return err
	}
	if err := k.nameServer(ctx, &cc.Cluster, spec.Hostname); err != nil {
		return err
	}
	return k3dclient.ClusterStart(ctx, k.rt, &cc.Cluster, k3d.ClusterStartOpts{
		WaitForServer:   cc.ClusterCreateOpts.WaitForServer,
		Timeout:         cc.ClusterCreateOpts.Timeout,
		NodeHooks:       cc.ClusterCreateOpts.NodeHooks,
		EnvironmentInfo: env,
		Intent:          k3d.IntentClusterCreate,
		HostAliases:     cc.ClusterCreateOpts.HostAliases,
	})
}

const serverEnv = "GOGC=50"

// kubeletConfig has every node drop the images it has not used for a day;
// the registry or a mirror still has them. Each node keeps its own copies,
// and by default the kubelet removes none until the VM's disk, which it
// takes for its own, is 85% full. Read by Kubernetes 1.32 and later.
var kubeletConfig = File{
	Path:    "/var/lib/rancher/k3s/agent/etc/kubelet.conf.d/50-cotton.conf",
	Content: []byte("apiVersion: kubelet.config.k8s.io/v1beta1\nkind: KubeletConfiguration\nimageMaximumGCAge: 24h\n"),
}

// extraHosts are a node container's own host entries. k3d appends
// host.k3d.internal to a node's /etc/hosts when it starts it, and Docker
// writes that file anew when it restarts the node itself.
func extraHosts(env *k3d.EnvironmentInfo) []string {
	if !env.HostGateway.IsValid() {
		return nil
	}
	return []string{k3d.DefaultK3dInternalHostRecord + ":" + env.HostGateway.String()}
}

// nameServer gives the created server node hostname on the cluster's
// network. k3d has no aliases, and Docker sets them on connecting only.
func (k *k3dClusters) nameServer(ctx context.Context, cl *k3d.Cluster, hostname string) error {
	for _, n := range cl.Nodes {
		if n.Role != k3d.ServerRole || hostname == "" {
			continue
		}
		if err := k.docker.NetworkDisconnect(ctx, cl.Network.Name, n.Name, false); err != nil {
			return fmt.Errorf("name %s: %w", n.Name, err)
		}
		if err := k.docker.NetworkConnect(ctx, cl.Network.Name, n.Name, &network.EndpointSettings{Aliases: []string{hostname}}); err != nil {
			return fmt.Errorf("name %s: %w", n.Name, err)
		}
	}
	return nil
}

func (k *k3dClusters) Start(ctx context.Context, name string) error {
	cl, err := k3dclient.ClusterGet(ctx, k.rt, &k3d.Cluster{Name: name})
	if err != nil {
		return err
	}
	// The k3d DNS fix rewrites resolv.conf to point at the host gateway on
	// every start, so a node started without the environment info fails
	// with "Host Gateway IP is missing". The k3d CLI gathers it the same way.
	env, err := k.environment(ctx, cl)
	if err != nil {
		return fmt.Errorf("start %s: %w", name, err)
	}
	return k3dclient.ClusterStart(ctx, k.rt, cl, k3d.ClusterStartOpts{WaitForServer: true, Timeout: 3 * time.Minute, EnvironmentInfo: env})
}

// environment gathers what k3d's start fixes need. It runs the cluster's
// shared tools container, so it is serialized with node operations.
func (k *k3dClusters) environment(ctx context.Context, cl *k3d.Cluster) (*k3d.EnvironmentInfo, error) {
	k.nodeOps.Lock()
	defer k.nodeOps.Unlock()
	return k.environmentLocked(ctx, cl)
}

// environmentLocked is environment with nodeOps held. k3d gives nodes the
// host address behind host.docker.internal on Docker Desktop only; on other
// engines (OrbStack) it uses the network gateway, which does not reach
// services listening on the Mac's loopback, where Cotton Cloud's API,
// webhooks, DNS and autoscaler endpoints are. host.docker.internal does on
// every engine that defines it, so it is used whenever it resolves.
func (k *k3dClusters) environmentLocked(ctx context.Context, cl *k3d.Cluster) (*k3d.EnvironmentInfo, error) {
	env, err := k3dclient.GatherEnvironmentInfo(ctx, k.rt, cl)
	if err != nil || docker.IsDockerDesktop(env.RuntimeInfo.OS) || cl.Network.Name == "host" {
		return env, err
	}
	if !k.hostIP.IsValid() {
		ip, err := k.resolveHost(ctx, cl, "host.docker.internal")
		if err != nil {
			slog.Warn("host.docker.internal does not resolve in containers: clusters reach the Mac through the network gateway", "error", err)
			return env, nil
		}
		k.hostIP = ip
	}
	env.HostGateway = k.hostIP
	return env, nil
}

// resolveHost looks a name up from inside the cluster's tools container.
func (k *k3dClusters) resolveHost(ctx context.Context, cl *k3d.Cluster, name string) (netip.Addr, error) {
	tools, err := k3dclient.EnsureToolsNode(ctx, k.rt, cl)
	if err != nil {
		return netip.Addr{}, err
	}
	defer func() {
		if err := k3dclient.NodeDelete(ctx, k.rt, tools, k3d.NodeDeleteOpts{SkipLBUpdate: true}); err != nil {
			slog.Warn("removing the k3d tools container", "node", tools.Name, "error", err)
		}
	}()
	logs, err := k.rt.ExecInNodeGetLogs(ctx, tools, []string{"sh", "-c", fmt.Sprintf(k3dclient.ResolveHostCmdGetEnt.Cmd, name)})
	if logs == nil {
		if err == nil {
			err = errors.New("no output")
		}
		return netip.Addr{}, fmt.Errorf("resolve %s: %w", name, err)
	}
	out, _ := io.ReadAll(logs)
	return parseGetent(string(out))
}

// parseGetent returns the first IPv4 address of getent ahostsv4's output.
func parseGetent(out string) (netip.Addr, error) {
	for _, line := range strings.Split(out, "\n") {
		if m := k3dclient.ResolveHostCmdGetEnt.LogMatcher.FindStringSubmatch(line); m != nil {
			return netip.ParseAddr(m[1])
		}
	}
	return netip.Addr{}, fmt.Errorf("no address in %q", strings.TrimSpace(out))
}

func (k *k3dClusters) Stop(ctx context.Context, name string) error {
	cl, err := k3dclient.ClusterGet(ctx, k.rt, &k3d.Cluster{Name: name})
	if err != nil {
		return err
	}
	k.forgetKube(name)
	slog.Info("stopping k3d cluster", "cluster", name)
	return k3dclient.ClusterStop(ctx, k.rt, cl)
}

func (k *k3dClusters) Delete(ctx context.Context, name string) error {
	k.forgetKube(name)
	cl, err := k.cluster(ctx, name)
	if err != nil || cl == nil {
		return err
	}
	slog.Info("deleting k3d cluster", "cluster", name)
	return k3dclient.ClusterDelete(ctx, k.rt, cl, k3d.ClusterDeleteOpts{SkipRegistryCheck: true})
}

func (k *k3dClusters) List(ctx context.Context, labels map[string]string) ([]string, error) {
	nodes, err := k.rt.GetNodesByLabel(ctx, labels)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var names []string
	for _, n := range nodes {
		c := n.RuntimeLabels[k3d.LabelClusterName]
		if c != "" && !seen[c] {
			seen[c] = true
			names = append(names, c)
		}
	}
	return names, nil
}

func (k *k3dClusters) Leftovers(ctx context.Context, prefix string) ([]string, error) {
	nodes, err := k.rt.GetNodesByLabel(ctx, map[string]string{"app": "k3d"})
	if err != nil {
		return nil, err
	}
	hasServer := map[string]bool{}
	for _, n := range nodes {
		c := n.RuntimeLabels[k3d.LabelClusterName]
		if !strings.HasPrefix(c, prefix) {
			continue
		}
		hasServer[c] = hasServer[c] || n.Role == k3d.ServerRole
	}
	var names []string
	for c, server := range hasServer {
		if !server {
			names = append(names, c)
		}
	}
	sort.Strings(names)
	return names, nil
}

func (k *k3dClusters) AddNode(ctx context.Context, cluster string, spec NodeSpec) error {
	cl, err := k3dclient.ClusterGet(ctx, k.rt, &k3d.Cluster{Name: cluster})
	if err != nil {
		return err
	}
	var specs []string
	for _, p := range spec.Ports {
		proto := p.Protocol
		if proto == "" {
			proto = "tcp"
		}
		specs = append(specs, fmt.Sprintf("127.0.0.1:%d-%d:%d-%d/%s",
			p.HostStart, p.HostStart+p.Count-1, p.ContainerStart, p.ContainerStart+p.Count-1, proto))
	}
	_, bindings, err := nat.ParsePortSpecs(specs)
	if err != nil {
		return err
	}
	labels := map[string]string{k3d.LabelRole: string(k3d.AgentRole), labelNodeSetup: NodeSetup}
	for key, v := range spec.Labels {
		labels[key] = v
	}
	// NodeAddToCluster copies a node of the same role, or the server when
	// there is no agent yet. Server-only flags and another group's labels
	// must not reach this node, so Cmd and Args are always set: non-empty
	// ones replace the copied ones.
	args := []string{}
	for key, v := range spec.KubeLabels {
		args = append(args, "--node-label="+key+"="+v)
	}
	for _, t := range spec.Taints {
		args = append(args, "--node-taint="+t)
	}
	for _, a := range spec.KubeletArgs {
		args = append(args, "--kubelet-arg="+a)
	}
	if len(args) == 0 {
		args = []string{"--node-label=cotton.cloud/agent=true"}
	}
	node := &k3d.Node{
		Name: spec.Name,
		Role: k3d.AgentRole,
		// The copied node's command includes its own args: replace it too,
		// or the new node inherits the copied node's labels and taints.
		Cmd:           k3d.DefaultRoleCmds[k3d.AgentRole],
		Image:         spec.Image,
		Ports:         bindings,
		Args:          args,
		RuntimeLabels: labels,
		Memory:        spec.Memory,
		Volumes:       spec.Volumes,
		Restart:       true,
	}
	k.nodeOps.Lock()
	defer k.nodeOps.Unlock()
	env, err := k.environmentLocked(ctx, cl)
	if err != nil {
		return fmt.Errorf("add node %s: %w", spec.Name, err)
	}
	node.ExtraHosts = extraHosts(env)
	slog.Info("adding node", "cluster", cluster, "node", spec.Name, "memory", spec.Memory, "cpus", spec.CPUs, "image", spec.Image)
	if err := k3dclient.NodeAddToCluster(ctx, k.rt, node, cl, k3d.NodeCreateOpts{Wait: true, Timeout: 3 * time.Minute, EnvironmentInfo: env,
		NodeHooks: []k3d.NodeHook{{Stage: k3d.LifecycleStagePreStart, Action: actions.WriteFileAction{
			Runtime: k.rt, Content: kubeletConfig.Content, Dest: kubeletConfig.Path, Mode: 0o644}}}}); err != nil {
		return err
	}
	return k.setCPUs(ctx, spec.Name, spec.CPUs)
}

// setCPUs sets a node container's CPU quota: k3d has no flag for it.
func (k *k3dClusters) setCPUs(ctx context.Context, ctr string, cpus float64) error {
	if cpus <= 0 {
		return nil
	}
	_, err := k.docker.ContainerUpdate(ctx, ctr, container.UpdateConfig{Resources: container.Resources{NanoCPUs: int64(cpus * 1e9)}})
	if err != nil {
		return fmt.Errorf("set CPU quota of %s: %w", ctr, err)
	}
	return nil
}

func (k *k3dClusters) StartNode(ctx context.Context, name string) error {
	n, err := k3dclient.NodeGet(ctx, k.rt, &k3d.Node{Name: name})
	if err != nil {
		return err
	}
	opts := &k3d.NodeStartOpts{Wait: true, Timeout: 3 * time.Minute, NodeHooks: n.HookActions}
	if cluster := n.RuntimeLabels[k3d.LabelClusterName]; cluster != "" {
		cl, err := k3dclient.ClusterGet(ctx, k.rt, &k3d.Cluster{Name: cluster})
		if err != nil {
			return err
		}
		if opts.EnvironmentInfo, err = k.environment(ctx, cl); err != nil {
			return fmt.Errorf("start node %s: %w", name, err)
		}
	}
	return k3dclient.NodeStart(ctx, k.rt, n, opts)
}

func (k *k3dClusters) DeleteNode(ctx context.Context, name string) error {
	// k3d's NodeGet reports a Docker failure and a missing node alike.
	if _, err := k.docker.ContainerInspect(ctx, name); cerrdefs.IsNotFound(err) {
		return nil
	} else if err != nil {
		return fmt.Errorf("inspect node %s: %w", name, err)
	}
	n, err := k3dclient.NodeGet(ctx, k.rt, &k3d.Node{Name: name})
	if err != nil {
		return err
	}
	k.nodeOps.Lock()
	defer k.nodeOps.Unlock()
	slog.Info("deleting node", "node", name)
	if err := k3dclient.NodeDelete(ctx, k.rt, n, k3d.NodeDeleteOpts{SkipLBUpdate: true}); err != nil {
		return err
	}
	// k3d only logs a container it could not delete.
	if _, err := k.docker.ContainerInspect(ctx, name); !cerrdefs.IsNotFound(err) {
		return fmt.Errorf("node %s is still there after its delete (inspect: %v)", name, err)
	}
	return nil
}

func (k *k3dClusters) Nodes(ctx context.Context, cluster string, labels map[string]string) ([]NodeInfo, error) {
	filter := map[string]string{k3d.LabelClusterName: cluster, k3d.LabelRole: string(k3d.AgentRole)}
	for key, v := range labels {
		filter[key] = v
	}
	nodes, err := k.rt.GetNodesByLabel(ctx, filter)
	if err != nil {
		return nil, err
	}
	old, err := k.outdated(ctx, cluster)
	if err != nil {
		return nil, err
	}
	var out []NodeInfo
	for _, n := range nodes {
		out = append(out, NodeInfo{Name: n.Name, Running: n.State.Running, Outdated: old[n.Name]})
	}
	return out, nil
}

// Kube caches a client per cluster: reading the kubeconfig runs a Docker
// exec. Create, Stop and Delete drop it, and so does Get when the cluster's
// endpoint or CA changed.
func (k *k3dClusters) Kube(ctx context.Context, cluster string) (kubernetes.Interface, error) {
	k.kubeMu.Lock()
	c, ok := k.kubes[cluster]
	k.kubeMu.Unlock()
	if ok {
		return c.client, nil
	}
	cl, err := k.cluster(ctx, cluster)
	if err != nil {
		return nil, err
	}
	if cl == nil {
		return nil, fmt.Errorf("cluster %s does not exist", cluster)
	}
	kc, err := k3dclient.KubeconfigGet(ctx, k.rt, cl)
	if err != nil {
		return nil, err
	}
	rc, err := clientcmd.NewDefaultClientConfig(*kc, &clientcmd.ConfigOverrides{}).ClientConfig()
	if err != nil {
		return nil, err
	}
	rc.Timeout = 30 * time.Second
	client, err := kubernetes.NewForConfig(rc)
	if err != nil {
		return nil, err
	}
	key := ""
	for _, c := range kc.Clusters {
		key = c.Server + string(c.CertificateAuthorityData)
	}
	k.kubeMu.Lock()
	defer k.kubeMu.Unlock()
	if k.kubes == nil {
		k.kubes = map[string]cachedKube{}
	}
	k.kubes[cluster] = cachedKube{key: key, client: client}
	return client, nil
}

// FreePort is a TCP port free on the Mac's loopback right now. Publish a
// port picked this way, not 0, when it must survive a container restart:
// Docker picks a new random port on every start.
func FreePort() (int, error) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return 0, err
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port, nil
}

// slogHook forwards k3d's warnings and errors to slog.
type slogHook struct{}

func (slogHook) Levels() []logrus.Level {
	return []logrus.Level{logrus.WarnLevel, logrus.ErrorLevel, logrus.FatalLevel, logrus.PanicLevel}
}

func (slogHook) Fire(e *logrus.Entry) error {
	slog.Warn("k3d: " + e.Message)
	return nil
}
