package observability

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func TestTargets(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	st.Create(model.KindDBInstance, "game-db", "", model.DBInstanceSpec{}, map[string]string{"Environment": "prod"})
	st.UpdateStatus(model.KindDBInstance, "game-db", store.StatusUpdate{Phase: store.PhaseActive,
		Status: model.DBStatus{Exporter: "exporter.game-db.rds.cotton.internal:9187"}})
	st.Create(model.KindDBInstance, "starting", "", model.DBInstanceSpec{}, nil)

	b, err := Targets(st)
	if err != nil {
		t.Fatal(err)
	}
	var got []target
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Targets[0] != "exporter.game-db.rds.cotton.internal:9187" ||
		got[0].Labels["service"] != "rds" || got[0].Labels["env"] != "prod" || got[0].Labels["db"] != "game-db" {
		t.Errorf("targets = %+v", got)
	}
}

func TestWriteConfig(t *testing.T) {
	s := &Stack{Instance: "t", Dir: t.TempDir()}
	h1, err := s.WriteConfig("4566")
	if err != nil {
		t.Fatal(err)
	}
	prom, err := os.ReadFile(filepath.Join(s.Dir, "prometheus", "prometheus.yml"))
	if err != nil || !strings.Contains(string(prom), "host.docker.internal:4566") {
		t.Errorf("prometheus.yml: %v\n%s", err, prom)
	}
	if _, err := os.Stat(filepath.Join(s.Dir, "grafana", "dashboards", "cotton.json")); err != nil {
		t.Error(err)
	}
	if h2, _ := s.WriteConfig("4566"); h2 != h1 {
		t.Error("hash is not stable")
	}
	if h3, _ := s.WriteConfig("4567"); h3 == h1 {
		t.Error("hash ignores the configuration")
	}
	for name := range s.Services(h1) {
		switch name {
		case "prometheus", "loki", "alertmanager", "grafana":
		default:
			t.Errorf("unexpected service %s", name)
		}
	}
}

func TestDashboardsParse(t *testing.T) {
	entries, _ := dashboards.ReadDir("dashboards")
	for _, e := range entries {
		b, _ := dashboards.ReadFile("dashboards/" + e.Name())
		var d struct {
			UID   string `json:"uid"`
			Title string `json:"title"`
		}
		if err := json.Unmarshal(b, &d); err != nil || d.UID == "" || d.Title == "" {
			t.Errorf("%s: %+v, %v", e.Name(), d, err)
		}
	}
}
