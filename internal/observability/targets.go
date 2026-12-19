package observability

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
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

// Env is an object's environment, for the env label every series carries:
// its "env" or "Environment" tag.
func Env(tags map[string]string) string { return model.Env(tags) }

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
				"service": service, "db": o.ID, "env": Env(o.Tags),
			}})
		}
	}
	sort.Slice(out, func(i, j int) bool { return strings.Join(out[i].Targets, ",") < strings.Join(out[j].Targets, ",") })
	return json.MarshalIndent(out, "", "  ")
}

// SyncTargets keeps the targets file current until ctx is done. Prometheus
// rereads it on its own.
func (s *Stack) SyncTargets(ctx context.Context, st *store.Store) {
	path := filepath.Join(s.Dir, "prometheus", "targets", "databases.json")
	var last []byte
	tick := time.NewTicker(5 * time.Second)
	defer tick.Stop()
	for {
		b, err := Targets(st)
		if err != nil {
			slog.Warn("list scrape targets", "error", err)
		} else if !bytes.Equal(b, last) {
			if err := writeFile(path, string(b)); err != nil {
				slog.Warn("write scrape targets", "error", err)
			} else {
				last = b
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-tick.C:
		}
	}
}
