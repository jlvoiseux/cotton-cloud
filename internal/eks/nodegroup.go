package eks

import (
	"context"
	"fmt"
	"github.com/jlvoiseux/cotton_cloud/internal/environments"
	"log/slog"
	"slices"
	"strconv"
	"strings"

	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// NodegroupReconciler keeps a node group's agent nodes at its desired size:
// the nodes of spec.NodeIndices() exist and run, others are removed.
// Scaling down removes the highest indices, unless the cluster autoscaler
// chose a node (model.EKSNodegroupSpec.RemoveNode).
type NodegroupReconciler struct {
	Instance string
	Store    *store.Store
	Clusters runtime.Clusters
	// Docker pulls amd64 node images.
	Docker runtime.Docker
	// MemoryScale is the share of an instance type's memory a node gets.
	MemoryScale float64
	// VolumesDir holds the Mac folders backing st1 (see ClusterReconciler).
	VolumesDir string
	// MaxCPUs bounds a node's CPU quota (the VM's CPUs); 0 for no bound.
	MaxCPUs func() float64
}

// SystemReserved is kept from a node's memory for k3s itself: allocatable
// memory is the node's cap minus this.
const SystemReserved = "256Mi"

var _ reconcile.Reconciler = (*NodegroupReconciler)(nil)

func (r *NodegroupReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var spec model.EKSNodegroupSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return reconcile.Outcome{}, err
	}
	cluster, err := r.Store.Get(model.KindEKSCluster, spec.Cluster)
	if err != nil {
		return reconcile.Outcome{}, fmt.Errorf("cluster %s: %w", spec.Cluster, err)
	}
	if (cluster.Phase == store.PhaseStopped || environments.Stopped(r.Store, cluster.Tags)) && !cluster.Deleting {
		// Its nodes stop with the cluster. The flag is checked too: the
		// cluster's phase lags while its stop runs, and starting a node
		// it just stopped would leave that node running.
		return reconcile.Outcome{Phase: store.PhaseStopped}, nil
	}
	if cluster.Phase != store.PhaseActive || cluster.Deleting {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	k3dCluster := model.K3dClusterName(r.Instance, spec.Cluster)
	image, err := r.image(ctx, spec)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	size, err := r.size(spec, o.Tags)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	nodes, err := r.Clusters.Nodes(ctx, k3dCluster, map[string]string{runtime.LabelID: o.ID})
	if err != nil {
		return reconcile.Outcome{}, err
	}
	kube, err := r.Clusters.Kube(ctx, k3dCluster)
	if err != nil {
		return reconcile.Outcome{}, err
	}

	// A node's index, in its name, fixes its host ports.
	prefix := strings.TrimSuffix(model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, 0), "0")
	indices := spec.NodeIndices()
	existing := map[int]runtime.NodeInfo{}
	for _, n := range nodes {
		i, err := strconv.Atoi(strings.TrimPrefix(n.Name, prefix))
		if err != nil || !strings.HasPrefix(n.Name, prefix) || !slices.Contains(indices, i) {
			if err := r.removeNode(ctx, kube, n.Name); err != nil {
				return reconcile.Outcome{}, err
			}
			continue
		}
		existing[i] = n
	}
	var names []string
	for _, i := range indices {
		n, ok := existing[i]
		switch {
		case !ok:
			// A node whose container vanished (deleted by hand, Docker
			// reset) leaves its Node object and k3s's node password, which
			// would refuse a new agent of the same name.
			if err := forgetNode(ctx, kube, model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, i)); err != nil {
				return reconcile.Outcome{}, err
			}
			if err := r.Clusters.AddNode(ctx, k3dCluster, r.nodeSpec(o.ID, spec, image, size, i)); err != nil {
				return reconcile.Outcome{}, fmt.Errorf("add node %d: %w", i, err)
			}
		case !n.Running:
			if err := r.Clusters.StartNode(ctx, n.Name); err != nil {
				return reconcile.Outcome{}, fmt.Errorf("start node %s: %w", n.Name, err)
			}
		}
		names = append(names, model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, i))
	}

	var prev model.EKSNodegroupStatus
	o.DecodeStatus(&prev)
	status := model.EKSNodegroupStatus{Nodes: names, Labels: kubeLabels(spec), Taints: kubeTaints(spec),
		MemoryBytes: size.MemoryBytes, VCPUs: size.VCPUs}
	// Active once every node has registered with the cluster, with the
	// group's current labels and taints.
	for _, name := range names {
		node, err := kube.CoreV1().Nodes().Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			if apierrors.IsNotFound(err) {
				status.Labels, status.Taints = prev.Labels, prev.Taints
				return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll, Status: status}, nil
			}
			return reconcile.Outcome{}, err
		}
		if err := syncNode(ctx, kube, node, prev, status); err != nil {
			return reconcile.Outcome{}, err
		}
	}
	return reconcile.Outcome{Status: status}, nil
}

// image is the node image for the group's architecture: amd64 nodes run
// an amd64 k3s image under emulation.
func (r *NodegroupReconciler) image(ctx context.Context, spec model.EKSNodegroupSpec) (string, error) {
	image, err := model.K3sImage(spec.Version)
	if err != nil {
		return "", err
	}
	arch, err := model.NodeArch(spec.AMIType)
	if err != nil || arch == "arm64" || r.Docker == nil {
		return image, err
	}
	tag := image + "-" + arch
	if err := r.Docker.PullPlatform(ctx, image, "linux/"+arch, tag); err != nil {
		return "", err
	}
	return tag, nil
}

// size is a node's memory and CPU cap: its first instance type's, scaled,
// unless the group's tags set them.
func (r *NodegroupReconciler) size(spec model.EKSNodegroupSpec, tags map[string]string) (model.Resources, error) {
	it := "t3.medium"
	if len(spec.InstanceTypes) > 0 {
		it = spec.InstanceTypes[0]
	}
	aws, err := model.InstanceType(it)
	if err != nil {
		return model.Resources{}, err
	}
	maxCPUs := 0.0
	if r.MaxCPUs != nil {
		maxCPUs = r.MaxCPUs()
	}
	return model.Scaled(aws, r.MemoryScale, tags, maxCPUs)
}

// kubeLabels are the labels every node of the group carries.
func kubeLabels(spec model.EKSNodegroupSpec) map[string]string {
	l := map[string]string{
		model.KubeLabelNodegroup:    spec.Name,
		model.KubeLabelCapacityType: spec.CapacityType,
	}
	if len(spec.InstanceTypes) > 0 {
		l["node.kubernetes.io/instance-type"] = spec.InstanceTypes[0]
	}
	for k, v := range spec.Labels {
		l[k] = v
	}
	return l
}

func kubeTaints(spec model.EKSNodegroupSpec) []corev1.Taint {
	var out []corev1.Taint
	for _, t := range spec.Taints {
		out = append(out, corev1.Taint{Key: t.Key, Value: t.Value, Effect: corev1.TaintEffect(model.KubeEffects[t.Effect])})
	}
	return out
}

// syncNode brings a registered node's labels and taints to the group's:
// labels and taints the group set before and no longer has are removed,
// others (set by Kubernetes or by hand) are left alone.
func syncNode(ctx context.Context, kube kubernetes.Interface, node *corev1.Node, prev, want model.EKSNodegroupStatus) error {
	changed := false
	if node.Labels == nil {
		node.Labels = map[string]string{}
	}
	for k := range prev.Labels {
		if _, keep := want.Labels[k]; !keep {
			if _, ok := node.Labels[k]; ok {
				delete(node.Labels, k)
				changed = true
			}
		}
	}
	for k, v := range want.Labels {
		if node.Labels[k] != v {
			node.Labels[k] = v
			changed = true
		}
	}
	managed := map[string]bool{}
	for _, t := range append(append([]corev1.Taint{}, prev.Taints...), want.Taints...) {
		managed[t.Key+":"+string(t.Effect)] = true
	}
	var taints []corev1.Taint
	for _, t := range node.Spec.Taints {
		if !managed[t.Key+":"+string(t.Effect)] {
			taints = append(taints, t)
		}
	}
	taints = append(taints, want.Taints...)
	if !sameTaints(taints, node.Spec.Taints) {
		node.Spec.Taints = taints
		changed = true
	}
	if !changed {
		return nil
	}
	_, err := kube.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	if err != nil {
		return fmt.Errorf("update labels and taints of %s: %w", node.Name, err)
	}
	return nil
}

func sameTaints(a, b []corev1.Taint) bool {
	if len(a) != len(b) {
		return false
	}
	set := map[string]bool{}
	for _, t := range a {
		set[t.Key+"="+t.Value+":"+string(t.Effect)] = true
	}
	for _, t := range b {
		if !set[t.Key+"="+t.Value+":"+string(t.Effect)] {
			return false
		}
	}
	return true
}

func (r *NodegroupReconciler) nodeSpec(id string, spec model.EKSNodegroupSpec, image string, size model.Resources, i int) runtime.NodeSpec {
	labels := runtime.ManagedLabels(r.Instance, model.KindEKSNodegroup, id)
	kubeLabels := kubeLabels(spec)
	var taints []string
	for _, t := range spec.Taints {
		taints = append(taints, t.Key+"="+t.Value+":"+model.KubeEffects[t.Effect])
	}
	ns := runtime.NodeSpec{
		Name:       model.K3dNodeName(r.Instance, spec.Cluster, spec.Name, i),
		Image:      image,
		Labels:     labels,
		KubeLabels: kubeLabels,
		Taints:     taints,
		Memory:     strconv.FormatInt(size.MemoryBytes/model.MiB, 10) + "m",
		CPUs:       size.VCPUs,
		Volumes:    model.NodeVolumes(r.Instance, spec.Cluster, r.VolumesDir),
		// k3d gives the node a /proc/meminfo of its cap, so the kubelet's
		// capacity is the cap; keep some of it for k3s itself.
		KubeletArgs: []string{"system-reserved=memory=" + SystemReserved},
	}
	if p := spec.UDP; p != nil {
		host := p.HostStart + i*p.Count
		kubeLabels[model.KubeLabelHostPortOffset] = strconv.Itoa(host - p.Start)
		ns.Ports = []runtime.PortRange{{HostStart: host, ContainerStart: p.Start, Count: p.Count, Protocol: "udp"}}
	}
	if i == 0 {
		for _, p := range spec.Ports {
			ns.Ports = append(ns.Ports, runtime.PortRange{HostStart: p.Host, ContainerStart: p.Node, Count: 1, Protocol: p.Protocol})
		}
	}
	return ns
}

// removeNode deletes the node's container, then its Node object, which
// k3s would otherwise keep as NotReady. Its pods are rescheduled.
func (r *NodegroupReconciler) removeNode(ctx context.Context, kube kubernetes.Interface, name string) error {
	slog.Info("removing node", "node", name)
	if err := r.Clusters.DeleteNode(ctx, name); err != nil {
		return fmt.Errorf("delete node %s: %w", name, err)
	}
	return forgetNode(ctx, kube, name)
}

// forgetNode deletes a node's Node object and its k3s node password, if
// any.
func forgetNode(ctx context.Context, kube kubernetes.Interface, name string) error {
	err := kube.CoreV1().Nodes().Delete(ctx, name, metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete Node object %s: %w", name, err)
	}
	err = kube.CoreV1().Secrets("kube-system").Delete(ctx, name+".node-password.k3s", metav1.DeleteOptions{})
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("delete node password of %s: %w", name, err)
	}
	return nil
}

func (r *NodegroupReconciler) Finalize(ctx context.Context, o *store.Object) error {
	var spec model.EKSNodegroupSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return err
	}
	k3dCluster := model.K3dClusterName(r.Instance, spec.Cluster)
	info, err := r.Clusters.Get(ctx, k3dCluster)
	if err != nil {
		return err
	}
	if info == nil {
		return nil // the cluster, and its nodes, are gone
	}
	nodes, err := r.Clusters.Nodes(ctx, k3dCluster, map[string]string{runtime.LabelID: o.ID})
	if err != nil {
		return err
	}
	var kube kubernetes.Interface
	if info.Running {
		if kube, err = r.Clusters.Kube(ctx, k3dCluster); err != nil {
			return err
		}
	}
	for _, n := range nodes {
		if kube == nil {
			if err := r.Clusters.DeleteNode(ctx, n.Name); err != nil {
				return err
			}
			continue
		}
		if err := r.removeNode(ctx, kube, n.Name); err != nil {
			return err
		}
	}
	return nil
}
