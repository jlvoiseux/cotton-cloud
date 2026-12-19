package observability

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

type target struct {
	Targets []string          `json:"targets"`
	Labels  map[string]string `json:"labels"`
}

// services names the database kinds as their labels.
var services = map[string]string{
	model.KindDBInstance:            "rds",
	model.KindDBCluster:             "docdb",
	model.KindCacheReplicationGroup: "cache",
}

// Targets lists the database exporters as Prometheus file_sd targets.
func Targets(st *store.Store) ([]byte, error) {
	out := []target{}
	for kind, service := range services {
		objs, err := st.List(kind)
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			var s model.DBStatus
			o.DecodeStatus(&s)
			// A stopped environment's exporters are stopped too: not a
			// target, or TargetDown fires for as long as it is stopped.
			if s.Exporter == "" || o.Deleting || o.Phase == store.PhaseStopped {
				continue
			}
			out = append(out, target{Targets: []string{s.Exporter}, Labels: map[string]string{
				"service": service, "db": o.ID, "env": model.Env(o.Tags),
			}})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.Join(out[i].Targets, ",") < strings.Join(out[j].Targets, ",") })
	return json.MarshalIndent(out, "", "  ")
}

// SyncTargets writes the targets file if the databases changed since
// the last call. Prometheus rereads it on its own.
func (s *Stack) SyncTargets(st *store.Store) {
	b, err := Targets(st)
	if err != nil {
		slog.Warn("list scrape targets", "error", err)
		return
	}
	if bytes.Equal(b, s.lastTargets) {
		return
	}
	if err := writeFile(filepath.Join(s.Dir, "prometheus", "targets", "databases.json"), string(b)); err != nil {
		slog.Warn("write scrape targets", "error", err)
		return
	}
	s.lastTargets = b
}
