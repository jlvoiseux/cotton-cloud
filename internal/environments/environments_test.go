package environments

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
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
	if _, err := st.Get(model.KindEnvironment, "dev"); err == nil {
		t.Error("a started environment keeps its record")
	}
	events, _ := st.Events(store.EventFilter{Kind: model.KindEnvironment, ID: "dev"})
	if len(events) < 2 || events[0].Reason != "Started" {
		t.Errorf("events = %+v", events)
	}
}

func TestBringUp(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	st.Create(model.KindEKSCluster, "dev", "", model.EKSClusterSpec{}, map[string]string{"env": "dev"})
	st.Create(model.KindDBInstance, "dev-db", "", map[string]any{}, map[string]string{"env": "dev"})
	if _, ok, _ := BringUp(st, "dev"); ok {
		t.Error("measured before convergence")
	}
	st.Record(model.KindEKSCluster, "dev", store.EventNormal, "Converged", "generation 1")
	if _, ok, _ := BringUp(st, "dev"); ok {
		t.Error("measured with one object pending")
	}
	st.Record(model.KindDBInstance, "dev-db", store.EventNormal, "Converged", "generation 1")
	if d, ok, err := BringUp(st, "dev"); !ok || err != nil || d < 0 {
		t.Errorf("bring-up %v %v %v", d, ok, err)
	}
	if _, ok, _ := BringUp(st, "none"); ok {
		t.Error("empty environment measured")
	}
}
