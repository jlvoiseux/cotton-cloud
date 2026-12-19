package eks

import (
	"context"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/environments"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func clusterFixture(t *testing.T) (*store.Store, *runtime.FakeClusters, *ClusterReconciler, *store.Object) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	st.Create(model.KindVPC, "vpc-1", "", model.VPCSpec{}, nil)
	o, _ := st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{Version: "1.33", VPCID: "vpc-1"}, nil)
	fc := runtime.NewFakeClusters()
	r := &ClusterReconciler{Instance: "t", Store: st, Clusters: fc, WebhookURL: "http://host.k3d.internal:4566/_cotton/eks/authenticate",
		Registries: func() (string, bool) { return "mirrors: {}", true }}
	return st, fc, r, o
}

func TestClusterWaitsForVPC(t *testing.T) {
	_, fc, r, o := clusterFixture(t)
	out, err := r.Reconcile(context.Background(), o)
	if err != nil || out.Phase != store.PhasePending || out.RequeueAfter == 0 {
		t.Errorf("out = %+v err %v, want pending until the VPC is active", out, err)
	}
	if fc.Cluster("t-dev") != nil {
		t.Error("cluster created before its VPC network")
	}
}

func TestClusterCreatedOnVPCNetwork(t *testing.T) {
	st, fc, r, o := clusterFixture(t)
	st.UpdateStatus(model.KindVPC, "vpc-1", store.StatusUpdate{Phase: store.PhaseActive})
	out, err := r.Reconcile(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	status := out.Status.(model.EKSClusterStatus)
	if status.Endpoint == "" || status.CAData == "" || status.K3dCluster != "t-dev" {
		t.Errorf("status = %+v", status)
	}
	c := fc.Cluster("t-dev")
	if c.Spec.Network != "t-vpc-1" || c.Spec.Image != model.K3sImages["1.33"] || c.Spec.Registries != "mirrors: {}" {
		t.Errorf("cluster spec = %+v", c.Spec)
	}
	args := strings.Join(c.Spec.ServerArgs, " ")
	for _, want := range []string{"authentication-token-webhook-config-file", "control-plane:NoSchedule", "--disable=traefik"} {
		if !strings.Contains(args, want) {
			t.Errorf("server args %q lack %q", args, want)
		}
	}
	if len(c.Spec.Files) != 1 || !strings.Contains(string(c.Spec.Files[0].Content), r.WebhookURL) {
		t.Errorf("webhook config not written: %+v", c.Spec.Files)
	}

	// Idempotent; a stopped cluster is started, not recreated.
	c.Running = false
	if _, err := r.Reconcile(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if !fc.Cluster("t-dev").Running || fc.Creates["t-dev"] != 1 {
		t.Errorf("running %v, created %d times", fc.Cluster("t-dev").Running, fc.Creates["t-dev"])
	}

	// What an interrupted create leaves (helpers, no server) is replaced.
	fc.Cluster("t-dev").Incomplete = true
	if _, err := r.Reconcile(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if c := fc.Cluster("t-dev"); c.Incomplete || !c.Running || fc.Creates["t-dev"] != 2 {
		t.Errorf("incomplete %v, running %v, created %d times", c.Incomplete, c.Running, fc.Creates["t-dev"])
	}

	if err := r.Finalize(context.Background(), o); err != nil || fc.Cluster("t-dev") != nil {
		t.Errorf("finalize: %v", err)
	}
}

func TestClusterStopsWithItsEnvironment(t *testing.T) {
	st, fc, r, _ := clusterFixture(t)
	ctx := context.Background()
	st.SetTags(model.KindEKSCluster, "dev", map[string]string{"env": "dev"})
	st.UpdateStatus(model.KindVPC, "vpc-1", store.StatusUpdate{Phase: store.PhaseActive})
	o, _ := st.Get(model.KindEKSCluster, "dev")
	if _, err := r.Reconcile(ctx, o); err != nil {
		t.Fatal(err)
	}
	fc.AddNode(ctx, "t-dev", runtime.NodeSpec{Name: "t-dev-game-0"})

	environments.Set(st, "dev", true)
	out, err := r.Reconcile(ctx, o)
	if err != nil || out.Phase != store.PhaseStopped {
		t.Fatalf("stopped env: %+v, %v", out, err)
	}
	if c := fc.Cluster("t-dev"); c.Running || c.Nodes["t-dev-game-0"].Running || fc.Creates["t-dev"] != 1 {
		t.Errorf("cluster running %v, node running %v, created %d times", c.Running, c.Nodes["t-dev-game-0"].Running, fc.Creates["t-dev"])
	}

	environments.Set(st, "dev", false)
	if out, err := r.Reconcile(ctx, o); err != nil || out.Phase != "" {
		t.Fatalf("started env: %+v, %v", out, err)
	}
	if c := fc.Cluster("t-dev"); !c.Running || !c.Nodes["t-dev-game-0"].Running {
		t.Error("cluster or node not started again")
	}
}

// A cluster created in a stopped environment is created, so the API can
// report its endpoint, then stopped.
func TestClusterCreatedInAStoppedEnvironment(t *testing.T) {
	st, fc, r, _ := clusterFixture(t)
	ctx := context.Background()
	st.SetTags(model.KindEKSCluster, "dev", map[string]string{"env": "dev"})
	st.UpdateStatus(model.KindVPC, "vpc-1", store.StatusUpdate{Phase: store.PhaseActive})
	environments.Set(st, "dev", true)
	o, _ := st.Get(model.KindEKSCluster, "dev")
	if out, err := r.Reconcile(ctx, o); err != nil || out.Phase != "" || fc.Creates["t-dev"] != 1 {
		t.Fatalf("first pass: %+v, %v, created %d times", out, err, fc.Creates["t-dev"])
	}
	if out, err := r.Reconcile(ctx, o); err != nil || out.Phase != store.PhaseStopped || fc.Cluster("t-dev").Running {
		t.Fatalf("second pass: %+v, %v", out, err)
	}
}

func TestFinalizeRemovesEmptyRetainVolume(t *testing.T) {
	for _, tc := range []struct {
		name string
		exit int
		kept bool
	}{{"empty", 0, false}, {"holds data", 1, true}} {
		t.Run(tc.name, func(t *testing.T) {
			_, _, r, o := clusterFixture(t)
			d := runtime.NewFakeDocker()
			d.ExecExit = tc.exit
			r.Docker = d
			gp3, retain := model.ClusterVolume("t", o.ID), model.ClusterRetainVolume("t", o.ID)
			d.Volumes[gp3], d.Volumes[retain] = true, true
			if err := r.Finalize(context.Background(), o); err != nil {
				t.Fatal(err)
			}
			if d.Volumes[gp3] || d.Volumes[retain] != tc.kept {
				t.Errorf("volumes left: %v, want retain kept=%v", d.Volumes, tc.kept)
			}
		})
	}

	// A missing retain volume is not created by the check.
	_, _, r, o := clusterFixture(t)
	d := runtime.NewFakeDocker()
	r.Docker = d
	if err := r.Finalize(context.Background(), o); err != nil || len(d.Runs) != 0 {
		t.Errorf("finalize: %v, runs %d", err, len(d.Runs))
	}
}
