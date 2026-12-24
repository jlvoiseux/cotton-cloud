package environments

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	appsv1 "k8s.io/api/apps/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/client-go/kubernetes/fake"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func TestStopAndStart(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{}, map[string]string{"env": "dev"})
	st.Create(model.KindDBInstance, "dev-db", "", map[string]any{}, map[string]string{"Environment": "dev"})
	st.Create(model.KindEKSCluster, "prod", "", model.EKSClusterSpec{}, map[string]string{"env": "prod"})
	st.Create(model.KindEKSCluster, "scratch", "", model.EKSClusterSpec{}, nil)

	resyncs := 0
	srv := httptest.NewServer(Handler(st, func() { resyncs++ }))
	defer srv.Close()
	resp, err := http.Post(srv.URL+"/_cotton/environments/dev/stop", "", nil)
	if err != nil || resp.StatusCode != http.StatusOK {
		t.Fatalf("stop: %v %v", resp, err)
	}
	if !Stopped(st, map[string]string{"env": "dev"}) || Stopped(st, map[string]string{"env": "prod"}) || Stopped(st, nil) {
		t.Error("only dev should be stopped")
	}
	if resyncs != 1 {
		t.Errorf("resyncs = %d", resyncs)
	}

	resp, _ = http.Get(srv.URL + "/_cotton/environments")
	var envs []Environment
	json.NewDecoder(resp.Body).Decode(&envs)
	resp.Body.Close()
	if len(envs) != 2 || envs[0].Name != "dev" || !envs[0].Stopped || len(envs[0].Clusters) != 1 || len(envs[0].Databases) != 1 || envs[1].Stopped {
		t.Errorf("envs = %+v", envs)
	}

	http.Post(srv.URL+"/_cotton/environments/dev/start", "", nil)
	if Stopped(st, map[string]string{"env": "dev"}) {
		t.Error("dev still stopped")
	}
	events, _ := st.Events(store.EventFilter{Kind: model.KindEnvironment, ID: "dev"})
	if len(events) < 2 || events[0].Reason != "Started" {
		t.Errorf("events = %+v", events)
	}
}

// The bring-up of an apply: the VPC converges long before there is a
// cluster, the cluster before its workloads are deployed.
func TestBringUp(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	ready := true
	asked := 0
	begin := time.Now()
	// at measures as if d had passed since the test began, and returns the
	// bring-up reported.
	at := func(d time.Duration) time.Duration {
		t.Helper()
		err := Measure(st, func(kind string) bool { return kind != model.KindIAMRole },
			func(string) bool { asked++; return ready }, begin.Add(d))
		if err != nil {
			t.Fatal(err)
		}
		rec, err := st.Get(model.KindEnvironment, "dev")
		if err != nil {
			return 0
		}
		var s status
		rec.DecodeStatus(&s)
		if s.Busy {
			return 0
		}
		return s.BringUp.Round(time.Second)
	}
	listed := func() time.Duration {
		t.Helper()
		envs, err := List(st)
		if err != nil || len(envs) != 1 {
			t.Fatalf("envs %+v %v", envs, err)
		}
		return envs[0].BringUp.Round(time.Second)
	}
	tags := map[string]string{"env": "dev"}
	phase := func(kind, id, phase string) {
		t.Helper()
		o, err := st.Get(kind, id)
		if err != nil {
			t.Fatal(err)
		}
		if err := st.UpdateStatus(kind, id, store.StatusUpdate{Phase: phase, ObservedGeneration: o.Generation}); err != nil {
			t.Fatal(err)
		}
	}
	want := func(what string, got, want time.Duration) {
		t.Helper()
		if got != want {
			t.Errorf("%s: %v, want %v", what, got, want)
		}
	}

	st.Create(model.KindIAMRole, "role", "", map[string]any{}, tags) // a plain record: never converges
	st.Create(model.KindVPC, "vpc-1", "", map[string]any{}, tags)
	want("nothing converged", at(time.Second), 0)
	phase(model.KindVPC, "vpc-1", store.PhaseActive)
	at(2 * time.Second)

	st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{}, tags)
	want("cluster converging", at(30*time.Second), 0)
	want("listed while converging", listed(), 0)
	phase(model.KindEKSCluster, "dev", store.PhaseActive)
	ready = false
	want("workloads starting", at(4*time.Minute), 0)
	ready = true
	want("complete", at(5*time.Minute), 5*time.Minute)
	want("listed", listed(), 5*time.Minute)
	want("nothing new", at(5*time.Minute+30*time.Second), 5*time.Minute)

	// The next resource of the same apply.
	st.Create(model.KindDBInstance, "dev-db", "", map[string]any{}, tags)
	want("one more resource", at(6*time.Minute), 0)
	phase(model.KindDBInstance, "dev-db", store.PhaseActive)
	want("complete again", at(7*time.Minute), 7*time.Minute)

	// A change to a resource counts too: the AWS provider restores a
	// snapshot, then modifies the instance, which stays active meanwhile.
	st.UpdateSpec(model.KindDBInstance, "dev-db", map[string]any{"changed": true})
	want("modified", at(7*time.Minute+10*time.Second), 0)
	phase(model.KindDBInstance, "dev-db", store.PhaseActive)
	want("modification applied", at(7*time.Minute+20*time.Second), 7*time.Minute+20*time.Second)

	// Later changes are not the bring-up, and no cluster is asked.
	asked = 0
	ready = false
	phase(model.KindDBInstance, "dev-db", store.PhasePending)
	want("a change an hour later", at(time.Hour), 7*time.Minute+20*time.Second)
	if asked != 0 {
		t.Error("clusters polled after the bring-up")
	}
	phase(model.KindDBInstance, "dev-db", store.PhaseActive)

	// Starting one that runs changes nothing.
	Set(st, "dev", false)
	want("started while running", listed(), 7*time.Minute+20*time.Second)

	// A stop and start measures from the start.
	Set(st, "dev", true)
	want("stopped", listed(), 0)
	at(time.Hour)
	Set(st, "dev", false)
	want("started", listed(), 0)
	ready = true
	want("back up", at(40*time.Second), 40*time.Second)

	// Destroyed and applied again: the earlier life's time is gone.
	record(st, "dev", status{ConvergedAt: begin.Add(-time.Hour), BringUp: time.Minute})
	for kind, id := range map[string]string{model.KindVPC: "vpc-1", model.KindEKSCluster: "dev", model.KindDBInstance: "dev-db"} {
		if err := st.Remove(kind, id); err != nil {
			t.Fatal(err)
		}
	}
	st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{}, tags)
	at(time.Minute)
	want("listed while applied again", listed(), 0)
	phase(model.KindEKSCluster, "dev", store.PhaseActive)
	want("up again", at(2*time.Minute), 2*time.Minute)
}

func TestWorkloadsReady(t *testing.T) {
	ctx := context.Background()
	two := int32(2)
	meta := metav1.ObjectMeta{Name: "x", Namespace: "x", Generation: 2}
	deployment := func(s appsv1.DeploymentStatus) *appsv1.Deployment {
		return &appsv1.Deployment{ObjectMeta: meta, Spec: appsv1.DeploymentSpec{Replicas: &two}, Status: s}
	}
	for name, c := range map[string]struct {
		obj  runtime.Object
		want bool
	}{
		"deployment ready":     {deployment(appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 2, AvailableReplicas: 2}), true},
		"deployment unseen":    {deployment(appsv1.DeploymentStatus{ObservedGeneration: 1, UpdatedReplicas: 2, AvailableReplicas: 2}), false},
		"deployment updating":  {deployment(appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 1, AvailableReplicas: 2}), false},
		"deployment starting":  {deployment(appsv1.DeploymentStatus{ObservedGeneration: 2, UpdatedReplicas: 2, AvailableReplicas: 1}), false},
		"stateful set, unset":  {&appsv1.StatefulSet{ObjectMeta: meta, Status: appsv1.StatefulSetStatus{ObservedGeneration: 2}}, false},
		"daemon set, one left": {&appsv1.DaemonSet{ObjectMeta: meta, Status: appsv1.DaemonSetStatus{ObservedGeneration: 2, DesiredNumberScheduled: 2, NumberReady: 1}}, false},
		"daemon set, no nodes": {&appsv1.DaemonSet{ObjectMeta: meta, Status: appsv1.DaemonSetStatus{ObservedGeneration: 2}}, true},
	} {
		if got, err := WorkloadsReady(ctx, fake.NewClientset(c.obj)); got != c.want || err != nil {
			t.Errorf("%s: %v %v", name, got, err)
		}
	}
}
