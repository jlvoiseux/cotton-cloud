package eks

import (
	"context"
	"strings"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/observability"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func addonFixture(t *testing.T, name string) (*store.Store, *runtime.FakeClusters, *AddonReconciler) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{Version: "1.33"}, map[string]string{"env": "dev"})
	st.Create(model.KindEKSAddon, "dev/"+name, "dev", model.EKSAddonSpec{Cluster: "dev", Name: name}, nil)
	fc := runtime.NewFakeClusters()
	return st, fc, &AddonReconciler{Instance: "t", Store: st, Clusters: fc, Observability: true}
}

func addonObj(t *testing.T, st *store.Store, id string) *store.Object {
	o, err := st.Get(model.KindEKSAddon, id)
	if err != nil {
		t.Fatal(err)
	}
	return o
}

func TestBuiltinAddonIsARecord(t *testing.T) {
	st, _, r := addonFixture(t, "coredns")
	out, err := r.Reconcile(context.Background(), addonObj(t, st, "dev/coredns"))
	if err != nil || out.Phase != "" {
		t.Errorf("out = %+v, %v; want active at once", out, err)
	}
}

func TestObservabilityAddonFailsWithoutStack(t *testing.T) {
	st, _, r := addonFixture(t, model.AddonObservability)
	r.Observability = false
	if _, err := r.Reconcile(context.Background(), addonObj(t, st, "dev/"+model.AddonObservability)); err == nil {
		t.Error("want an error while the stack is off")
	}
}

func TestObservabilityAddon(t *testing.T) {
	st, fc, r := addonFixture(t, model.AddonObservability)
	ctx := context.Background()
	id := "dev/" + model.AddonObservability

	out, err := r.Reconcile(ctx, addonObj(t, st, id))
	if err != nil || out.Phase != store.PhasePending {
		t.Fatalf("out = %+v, %v; want pending until the cluster is active", out, err)
	}

	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	out, err = r.Reconcile(ctx, addonObj(t, st, id))
	if err != nil || out.Phase != store.PhasePending {
		t.Fatalf("out = %+v, %v; want pending until the collector runs", out, err)
	}
	kube := fc.Cluster("t-dev").Kube
	cm, err := kube.CoreV1().ConfigMaps(observability.AddonNamespace).Get(ctx, "cotton-alloy", metav1.GetOptions{})
	if err != nil {
		t.Fatalf("config map: %v", err)
	}
	if want := observability.AlloyConfig("dev", "dev"); cm.Data["config.alloy"] != want {
		t.Errorf("alloy config = %q", cm.Data["config.alloy"])
	}

	// Ready deployments make it active; applying again is idempotent.
	for _, name := range observability.AddonDeployments {
		d, err := kube.AppsV1().Deployments(observability.AddonNamespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			t.Fatal(err)
		}
		d.Status.ReadyReplicas = 1
		kube.AppsV1().Deployments(observability.AddonNamespace).UpdateStatus(ctx, d, metav1.UpdateOptions{})
	}
	out, err = r.Reconcile(ctx, addonObj(t, st, id))
	if err != nil || out.Phase != "" {
		t.Fatalf("out = %+v, %v; want active", out, err)
	}

	if err := r.Finalize(ctx, addonObj(t, st, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().Namespaces().Get(ctx, observability.AddonNamespace, metav1.GetOptions{}); err == nil {
		t.Error("namespace survived")
	}
	for _, n := range observability.AddonClusterObjects {
		if _, err := kube.RbacV1().ClusterRoles().Get(ctx, n, metav1.GetOptions{}); err == nil {
			t.Errorf("cluster role %s survived", n)
		}
	}

	// Finalizing after the cluster is gone is a no-op.
	fc.Delete(ctx, "t-dev")
	if err := r.Finalize(ctx, addonObj(t, st, id)); err != nil {
		t.Errorf("finalize without cluster: %v", err)
	}
}

func TestEBSAddon(t *testing.T) {
	st, fc, r := addonFixture(t, model.AddonEBSCSI)
	ctx := context.Background()
	id := "dev/" + model.AddonEBSCSI
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	out, err := r.Reconcile(ctx, addonObj(t, st, id))
	if err != nil || out.Phase != store.PhasePending {
		t.Fatalf("out = %+v, %v; want pending until the provisioner runs", out, err)
	}
	kube := fc.Cluster("t-dev").Kube
	classes, _ := kube.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{})
	got := map[string]string{}
	for _, c := range classes.Items {
		got[c.Name] = string(*c.ReclaimPolicy)
		if c.Provisioner != EBSProvisioner {
			t.Errorf("%s provisioner %s", c.Name, c.Provisioner)
		}
	}
	if len(got) != 3 || got["gp3"] != "Delete" || got["gp3-retain"] != "Retain" || got["st1"] != "Retain" {
		t.Errorf("classes = %v", got)
	}
	cm, _ := kube.CoreV1().ConfigMaps("kube-system").Get(ctx, "ebs-csi-config", metav1.GetOptions{})
	if !strings.Contains(cm.Data["config.json"], `"sharedFileSystemPath": "/var/lib/cotton/ebs-retain"`) {
		t.Errorf("config = %s", cm.Data["config.json"])
	}
	d, _ := kube.AppsV1().Deployments("kube-system").Get(ctx, "ebs-csi-controller", metav1.GetOptions{})
	d.Status.ReadyReplicas = 1
	kube.AppsV1().Deployments("kube-system").UpdateStatus(ctx, d, metav1.UpdateOptions{})
	if out, err := r.Reconcile(ctx, addonObj(t, st, id)); err != nil || out.Phase != "" {
		t.Fatalf("out = %+v, %v; want active", out, err)
	}
	if err := r.Finalize(ctx, addonObj(t, st, id)); err != nil {
		t.Fatal(err)
	}
	if classes, _ := kube.StorageV1().StorageClasses().List(ctx, metav1.ListOptions{}); len(classes.Items) != 0 {
		t.Errorf("classes left: %d", len(classes.Items))
	}
}

func TestAddonFinalizeWaitsForItsCluster(t *testing.T) {
	st, fc, r := addonFixture(t, model.AddonObservability)
	ctx := context.Background()
	id := "dev/" + model.AddonObservability
	fc.Create(ctx, runtime.ClusterSpec{Name: "t-dev"})
	st.UpdateStatus(model.KindEKSCluster, "dev", store.StatusUpdate{Phase: store.PhaseActive})
	if _, err := r.Reconcile(ctx, addonObj(t, st, id)); err != nil {
		t.Fatal(err)
	}
	kube := fc.Cluster("t-dev").Kube

	// A stopped cluster keeps the add-on's objects: retry.
	fc.Stop(ctx, "t-dev")
	if err := r.Finalize(ctx, addonObj(t, st, id)); err == nil {
		t.Fatal("finalized while the cluster is stopped")
	}
	// Removing needs the objects' names only, even with the stack off.
	fc.Start(ctx, "t-dev")
	r.Observability = false
	if err := r.Finalize(ctx, addonObj(t, st, id)); err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().Namespaces().Get(ctx, observability.AddonNamespace, metav1.GetOptions{}); err == nil {
		t.Error("namespace survived")
	}
}
