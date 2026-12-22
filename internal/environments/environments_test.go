package environments

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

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

func TestBringUp(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	all := func(string) bool { return true }
	bringUp := func() time.Duration {
		t.Helper()
		envs, err := List(st)
		if err != nil || len(envs) != 1 {
			t.Fatalf("envs %+v %v", envs, err)
		}
		return envs[0].BringUp
	}
	converge := func(kind, id string) {
		t.Helper()
		st.UpdateStatus(kind, id, store.StatusUpdate{Phase: store.PhaseActive})
		o, _ := st.Get(kind, id)
		if err := Converged(st, o, all); err != nil {
			t.Fatal(err)
		}
	}
	st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{}, map[string]string{"env": "dev"})
	st.Create(model.KindDBInstance, "dev-db", "", map[string]any{}, map[string]string{"env": "dev"})
	converge(model.KindEKSCluster, "dev")
	if bringUp() != 0 {
		t.Error("measured with one object pending")
	}
	converge(model.KindDBInstance, "dev-db")
	first := bringUp()
	if first <= 0 {
		t.Fatalf("bring-up %v", first)
	}
	// Measured once: a later convergence (a resync, an update) keeps it.
	converge(model.KindDBInstance, "dev-db")
	if bringUp() != first {
		t.Error("measured again without a start")
	}

	// Starting one that runs changes nothing.
	Set(st, "dev", false)
	if bringUp() != first {
		t.Error("starting a running environment dropped its bring-up")
	}

	// A stop and start measures from the start.
	Set(st, "dev", true)
	if bringUp() != 0 {
		t.Error("a stopped environment shows a bring-up")
	}
	Set(st, "dev", false)
	st.UpdateStatus(model.KindDBInstance, "dev-db", store.StatusUpdate{Phase: store.PhaseStopped})
	converge(model.KindEKSCluster, "dev")
	if bringUp() != 0 {
		t.Error("measured with the database still stopped")
	}
	converge(model.KindDBInstance, "dev-db")
	if d := bringUp(); d <= 0 || d == first {
		t.Errorf("bring-up after start %v (first %v)", d, first)
	}

	// Plain records (no reconciler) do not hold it back.
	st.Create(model.KindIAMRole, "role", "", map[string]any{}, map[string]string{"env": "other"})
	st.Create(model.KindEKSCluster, "other", "", model.EKSClusterSpec{}, map[string]string{"env": "other"})
	st.UpdateStatus(model.KindEKSCluster, "other", store.StatusUpdate{Phase: store.PhaseActive})
	o, _ := st.Get(model.KindEKSCluster, "other")
	Converged(st, o, func(kind string) bool { return kind == model.KindEKSCluster })
	rec, err := st.Get(model.KindEnvironment, "other")
	if err != nil {
		t.Fatal("no bring-up recorded for other")
	}
	var s status
	rec.DecodeStatus(&s)
	if s.BringUp <= 0 {
		t.Errorf("other: %+v", s)
	}
}
