package eks

import (
	"context"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func nodegroupFixture(t *testing.T, spec model.EKSNodegroupSpec) (*store.Store, *runtime.FakeClusters, *NodegroupReconciler) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{Version: "1.33"}, nil)
	spec.Cluster, spec.Version, spec.CapacityType = "dev", "1.33", "ON_DEMAND"
	if spec.InstanceTypes == nil {
		spec.InstanceTypes = []string{"t3.medium"} // the API's default
	}
	st.Create(model.KindEKSNodegroup, "dev/"+spec.Name, "dev", spec, nil)
	return st, runtime.NewFakeClusters(), &NodegroupReconciler{Instance: "t", Store: st}
}

func get(t *testing.T, st *store.Store, id string) *store.Object {
	o, err := st.Get(model.KindEKSNodegroup, id)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestNodegroupWaitsForCluster(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{Name: "game", DesiredSize: 1})
	r.Clusters = fc
	out, err := r.Reconcile(context.Background(), get(t, st, "dev/game"))
	if err != nil || out.Phase != store.PhasePending {
		t.Errorf("out = %+v, %v; want pending until the cluster is active", out, err)
	}
}

func TestNodegroupScales(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{
		Name: "game", MinSize: 0, MaxSize: 3, DesiredSize: 2,
		Labels: map[string]string{"role": "game"},
		Taints: []model.Taint{{Key: "agones.dev/gameservers", Value: "true", Effect: "NO_EXECUTE"}},
		UDP:    &model.NodePorts{Start: 7000, Count: 100, HostStart: 17000},
	})
	r.Clusters = fc
	ctx := context.Background()
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})

	out, err := r.Reconcile(ctx, get(t, st, "dev/game"))
	if err != nil || out.Phase != "" && out.Phase != store.PhaseActive {
		t.Fatalf("out = %+v, %v", out, err)
	}
	c := fc.Cluster("t-dev")
	if len(c.Nodes) != 2 {
		t.Fatalf("nodes = %v", c.Nodes)
	}
	n1 := c.Nodes["t-dev-game-1"]
	if n1 == nil {
		t.Fatalf("no node t-dev-game-1 in %v", c.Nodes)
	}
	if n1.Spec.KubeLabels[model.KubeLabelNodegroup] != "game" || n1.Spec.KubeLabels["role"] != "game" ||
		n1.Spec.KubeLabels[model.KubeLabelHostPortOffset] != "10100" {
		t.Errorf("kube labels = %v", n1.Spec.KubeLabels)
	}
	if len(n1.Spec.Taints) != 1 || n1.Spec.Taints[0] != "agones.dev/gameservers=true:NoExecute" {
		t.Errorf("taints = %v", n1.Spec.Taints)
	}
	if p := n1.Spec.Ports; len(p) != 1 || p[0] != (runtime.PortRange{HostStart: 17100, ContainerStart: 7000, Count: 100, Protocol: "udp"}) {
		t.Errorf("ports = %+v", p)
	}
	if n1.Spec.Image != model.K3sImages["1.33"] {
		t.Errorf("image = %s", n1.Spec.Image)
	}

	// A dead node is restarted.
	fc.StopNode("t-dev-game-0")
	if _, err := r.Reconcile(ctx, get(t, st, "dev/game")); err != nil {
		t.Fatal(err)
	}
	if !c.Nodes["t-dev-game-0"].Running {
		t.Error("stopped node not restarted")
	}

	// Scale down to 1: the highest index goes, with its Node object.
	var spec model.EKSNodegroupSpec
	get(t, st, "dev/game").DecodeSpec(&spec)
	spec.DesiredSize = 1
	st.UpdateSpec(model.KindEKSNodegroup, "dev/game", spec)
	if _, err := r.Reconcile(ctx, get(t, st, "dev/game")); err != nil {
		t.Fatal(err)
	}
	if _, ok := c.Nodes["t-dev-game-1"]; ok || len(c.Nodes) != 1 {
		t.Errorf("nodes after scale down = %v", c.Nodes)
	}
	nodes, _ := c.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if len(nodes.Items) != 1 || nodes.Items[0].Name != "t-dev-game-0" {
		t.Errorf("Node objects = %v", nodes.Items)
	}

	if err := r.Finalize(ctx, get(t, st, "dev/game")); err != nil {
		t.Fatal(err)
	}
	nodes, _ = c.Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if len(c.Nodes) != 0 || len(nodes.Items) != 0 {
		t.Errorf("after finalize: %d nodes, %d Node objects", len(c.Nodes), len(nodes.Items))
	}
}

func TestNodegroupFinalizeWithoutCluster(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{Name: "game", DesiredSize: 1})
	r.Clusters = fc
	if err := r.Finalize(context.Background(), get(t, st, "dev/game")); err != nil {
		t.Errorf("finalize with the cluster gone: %v", err)
	}
}

func TestNodegroupForgetsVanishedNode(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{Name: "game", MinSize: 1, MaxSize: 1, DesiredSize: 1})
	r.Clusters = fc
	ctx := context.Background()
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	// The container is gone but k3s remembers the node and its password.
	kube := fc.Cluster("t-dev").Kube
	kube.CoreV1().Nodes().Create(ctx, &corev1.Node{ObjectMeta: metav1.ObjectMeta{Name: "t-dev-game-0"}}, metav1.CreateOptions{})
	kube.CoreV1().Secrets("kube-system").Create(ctx, &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Name: "t-dev-game-0.node-password.k3s", Namespace: "kube-system"}}, metav1.CreateOptions{})

	if _, err := r.Reconcile(ctx, get(t, st, "dev/game")); err != nil {
		t.Fatal(err)
	}
	if fc.Cluster("t-dev").Nodes["t-dev-game-0"] == nil {
		t.Fatal("node not recreated")
	}
	if _, err := kube.CoreV1().Secrets("kube-system").Get(ctx, "t-dev-game-0.node-password.k3s", metav1.GetOptions{}); err == nil {
		t.Error("stale node password kept: the new agent would be refused")
	}
}

func TestNodegroupCapsAndRelabels(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{
		Name: "sys", MaxSize: 2, DesiredSize: 1, InstanceTypes: []string{"m7g.xlarge"}, AMIType: "AL2023_ARM_64_STANDARD",
		Labels: map[string]string{"role": "system", "old": "x"},
		Taints: []model.Taint{{Key: "dedicated", Value: "sys", Effect: "NO_SCHEDULE"}},
	})
	r.Clusters, r.MemoryScale, r.VolumesDir = fc, 0.5, "/vols"
	r.MaxCPUs = func() float64 { return 3 }
	ctx := context.Background()
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	out, err := r.Reconcile(ctx, get(t, st, "dev/sys"))
	if err != nil {
		t.Fatal(err)
	}
	n := fc.Cluster("t-dev").Nodes["t-dev-sys-0"]
	if n.Spec.Memory != "8192m" || n.Spec.CPUs != 3 {
		t.Errorf("caps = %s, %g; want half of 16 GiB and the VM's 3 CPUs", n.Spec.Memory, n.Spec.CPUs)
	}
	if n.Spec.Image != model.K3sImages["1.33"] {
		t.Errorf("node image = %s", n.Spec.Image)
	}
	if len(n.Spec.Volumes) != 3 || n.Spec.Volumes[2] != "/vols/t/dev/st1:"+model.NodePathST1 {
		t.Errorf("volumes = %v", n.Spec.Volumes)
	}
	st.UpdateStatus(model.KindEKSNodegroup, "dev/sys", store.StatusUpdate{Phase: store.PhaseActive, Status: out.Status})

	// A label and a taint change reach the registered node; labels set by
	// others stay.
	kube := fc.Cluster("t-dev").Kube
	node, _ := kube.CoreV1().Nodes().Get(ctx, "t-dev-sys-0", metav1.GetOptions{})
	node.Labels["kubernetes.io/hostname"] = "t-dev-sys-0"
	node.Spec.Taints = append(node.Spec.Taints, corev1.Taint{Key: "node.kubernetes.io/not-ready", Effect: corev1.TaintEffectNoSchedule})
	kube.CoreV1().Nodes().Update(ctx, node, metav1.UpdateOptions{})
	o := get(t, st, "dev/sys")
	var spec model.EKSNodegroupSpec
	o.DecodeSpec(&spec)
	spec.Labels = map[string]string{"role": "infra"}
	spec.Taints = []model.Taint{{Key: "x", Effect: "NO_EXECUTE"}}
	st.UpdateSpec(o.Kind, o.ID, spec)
	if _, err := r.Reconcile(ctx, get(t, st, "dev/sys")); err != nil {
		t.Fatal(err)
	}
	node, _ = kube.CoreV1().Nodes().Get(ctx, "t-dev-sys-0", metav1.GetOptions{})
	if node.Labels["role"] != "infra" || node.Labels["old"] != "" || node.Labels["kubernetes.io/hostname"] == "" {
		t.Errorf("labels = %v", node.Labels)
	}
	if len(node.Spec.Taints) != 2 || node.Spec.Taints[1].Key != "x" || node.Spec.Taints[0].Key != "node.kubernetes.io/not-ready" {
		t.Errorf("taints = %v", node.Spec.Taints)
	}
}

func TestNodegroupFixedPortsOnNodeZero(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{
		Name: "p4", MaxSize: 2, DesiredSize: 2,
		Ports: []model.FixedPort{{Host: 1666, Node: 31666, Protocol: "tcp"}},
	})
	r.Clusters = fc
	ctx := context.Background()
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	if _, err := r.Reconcile(ctx, get(t, st, "dev/p4")); err != nil {
		t.Fatal(err)
	}
	nodes := fc.Cluster("t-dev").Nodes
	if p := nodes["t-dev-p4-0"].Spec.Ports; len(p) != 1 || p[0] != (runtime.PortRange{HostStart: 1666, ContainerStart: 31666, Count: 1, Protocol: "tcp"}) {
		t.Errorf("node 0 ports = %+v", p)
	}
	if p := nodes["t-dev-p4-1"].Spec.Ports; len(p) != 0 {
		t.Errorf("node 1 ports = %+v", p)
	}
}

// A node whose container went before its Node object (a scale-down cut
// short) does not stay behind as NotReady.
func TestNodegroupForgetsRemovedNodes(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{Name: "game", MaxSize: 2, DesiredSize: 2})
	r.Clusters = fc
	ctx := context.Background()
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	out, err := r.Reconcile(ctx, get(t, st, "dev/game"))
	if err != nil {
		t.Fatal(err)
	}
	st.UpdateStatus(model.KindEKSNodegroup, "dev/game", store.StatusUpdate{Phase: store.PhaseActive, Status: out.Status})
	o := get(t, st, "dev/game")
	var spec model.EKSNodegroupSpec
	o.DecodeSpec(&spec)
	spec.DesiredSize = 1
	st.UpdateSpec(o.Kind, o.ID, spec)
	gone := out.Status.(model.EKSNodegroupStatus).Nodes[1]
	fc.DeleteNode(ctx, gone)
	if _, err := r.Reconcile(ctx, get(t, st, "dev/game")); err != nil {
		t.Fatal(err)
	}
	nodes, _ := fc.Cluster("t-dev").Kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if len(nodes.Items) != 1 || nodes.Items[0].Name == gone {
		t.Errorf("%d Node objects left", len(nodes.Items))
	}
}

func TestNodegroupReplacesOutdatedNodes(t *testing.T) {
	st, fc, r := nodegroupFixture(t, model.EKSNodegroupSpec{Name: "game", MaxSize: 2, DesiredSize: 2})
	r.Clusters = fc
	ctx := context.Background()
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	if _, err := r.Reconcile(ctx, get(t, st, "dev/game")); err != nil {
		t.Fatal(err)
	}
	c := fc.Cluster("t-dev")
	old, kept := c.Nodes["t-dev-game-0"], c.Nodes["t-dev-game-1"]
	old.Outdated = true
	if _, err := r.Reconcile(ctx, get(t, st, "dev/game")); err != nil {
		t.Fatal(err)
	}
	if n := c.Nodes["t-dev-game-0"]; n == nil || n == old || c.Nodes["t-dev-game-1"] != kept {
		t.Errorf("nodes = %v; want only the outdated one replaced", c.Nodes)
	}
}
