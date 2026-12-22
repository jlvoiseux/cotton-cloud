// Package environments stops and starts whole environments, like stopping
// EC2 instances: clusters and databases stop with their state kept, to
// leave memory to engine builds, and start again as they were.
//
// An environment is the set of objects tagged with its name (model.Env).
// Its stopped flag is a record in the store; reconcilers check it and
// converge to stopped or running.
package environments

import (
	"errors"
	"net/http"
	"sort"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/server"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Stopped reports whether the environment of an object with these tags is
// stopped.
func Stopped(st *store.Store, tags map[string]string) bool {
	env := model.Env(tags)
	if env == "" {
		return false
	}
	o, err := st.Get(model.KindEnvironment, env)
	if err != nil {
		return false
	}
	var spec model.EnvironmentSpec
	o.DecodeSpec(&spec)
	return spec.Stopped
}

// Environment is one environment as the API reports it.
type Environment struct {
	Name      string   `json:"name"`
	Stopped   bool     `json:"stopped"`
	Clusters  []string `json:"clusters"`
	Databases []string `json:"databases"`
	// BringUp is how long its objects took to converge after its last
	// start or first apply; 0 until they all have.
	BringUp time.Duration `json:"bringUpNanos"`
}

// status is an environment record's status: its last bring-up.
type status struct {
	// Since is when the environment was last started; zero if never.
	Since time.Time `json:"since,omitzero"`
	// ConvergedAt is when all its objects last converged together, and
	// BringUp how long that took.
	ConvergedAt time.Time     `json:"convergedAt,omitzero"`
	BringUp     time.Duration `json:"bringUpNanos,omitempty"`
}

// Converged records the bring-up of o's environment if o was the last of
// its objects to converge since the environment was started or first
// applied. Objects of kinds without a reconciler (reconciled false) are
// plain records and do not count. The reconcilers call it on each
// convergence.
func Converged(st *store.Store, o *store.Object, reconciled func(kind string) bool) error {
	env := model.Env(o.Tags)
	if env == "" {
		return nil
	}
	var s status
	var spec model.EnvironmentSpec
	rec, err := st.Get(model.KindEnvironment, env)
	if err == nil {
		rec.DecodeSpec(&spec)
		rec.DecodeStatus(&s)
		if spec.Stopped {
			return nil
		}
	}
	objs, err := st.ListAll()
	if err != nil {
		return err
	}
	// The bring-up starts at the later of the last start and the oldest
	// object: one destroyed and applied again starts afresh.
	var oldest time.Time
	for _, m := range objs {
		if model.Env(m.Tags) != env || !reconciled(m.Kind) || m.Deleting {
			continue
		}
		if m.Phase != store.PhaseActive {
			return nil
		}
		if oldest.IsZero() || m.CreatedAt.Before(oldest) {
			oldest = m.CreatedAt
		}
	}
	start := oldest
	if s.Since.After(start) {
		start = s.Since
	}
	if start.IsZero() || !s.ConvergedAt.Before(start) {
		return nil // nothing to measure, or measured already
	}
	now := time.Now()
	s.ConvergedAt, s.BringUp = now, now.Sub(start)
	if rec == nil {
		var exists *apierr.AlreadyExistsError
		if _, err := st.Create(model.KindEnvironment, env, "", model.EnvironmentSpec{}, nil); err != nil && !errors.As(err, &exists) {
			return err
		}
	}
	return st.UpdateStatus(model.KindEnvironment, env, store.StatusUpdate{Phase: store.PhaseActive, Status: s})
}

// members are the kinds stopping an environment acts on directly. Node
// groups and add-ons follow their cluster; DocumentDB instances their
// cluster.
var members = map[string]bool{
	model.KindEKSCluster:            false,
	model.KindDBInstance:            true,
	model.KindDBCluster:             true,
	model.KindCacheReplicationGroup: true,
}

// List returns every environment some object is tagged with, or that was
// stopped.
func List(st *store.Store) ([]Environment, error) {
	envs := map[string]*Environment{}
	get := func(name string) *Environment {
		if envs[name] == nil {
			envs[name] = &Environment{Name: name, Clusters: []string{}, Databases: []string{}}
		}
		return envs[name]
	}
	for kind, isDB := range members {
		objs, err := st.List(kind)
		if err != nil {
			return nil, err
		}
		for _, o := range objs {
			name := model.Env(o.Tags)
			if name == "" {
				continue
			}
			e := get(name)
			if isDB {
				e.Databases = append(e.Databases, o.ID)
			} else {
				e.Clusters = append(e.Clusters, o.ID)
			}
		}
	}
	records, err := st.List(model.KindEnvironment)
	if err != nil {
		return nil, err
	}
	for _, o := range records {
		var spec model.EnvironmentSpec
		o.DecodeSpec(&spec)
		if envs[o.ID] == nil && !spec.Stopped {
			continue // destroyed: only its last bring-up is left
		}
		var s status
		o.DecodeStatus(&s)
		e := get(o.ID)
		e.Stopped = spec.Stopped
		if !spec.Stopped && !s.ConvergedAt.Before(s.Since) {
			e.BringUp = s.BringUp
		}
	}
	var out []Environment
	for _, e := range envs {
		sort.Strings(e.Clusters)
		sort.Strings(e.Databases)
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Set stops or starts an environment. Starting one starts the measure of
// its bring-up.
func Set(st *store.Store, env string, stopped bool) error {
	var before model.EnvironmentSpec
	o, err := st.Get(model.KindEnvironment, env)
	exists := err == nil
	if exists {
		o.DecodeSpec(&before)
	}
	switch {
	case exists:
		if err := st.UpdateSpec(model.KindEnvironment, env, model.EnvironmentSpec{Stopped: stopped}); err != nil {
			return err
		}
	case stopped:
		if _, err := st.Create(model.KindEnvironment, env, "", model.EnvironmentSpec{Stopped: true}, nil); err != nil {
			return err
		}
	}
	// Running is the default: an environment never stopped needs no record.
	if !stopped && before.Stopped {
		if err := st.UpdateStatus(model.KindEnvironment, env, store.StatusUpdate{Phase: store.PhaseActive, Status: status{Since: time.Now()}}); err != nil {
			return err
		}
	}
	reason := "Started"
	if stopped {
		reason = "Stopped"
	}
	st.Record(model.KindEnvironment, env, store.EventNormal, reason, "")
	return nil
}

// Handler serves /_cotton/environments: GET lists them, POST
// /_cotton/environments/{env}/stop and .../start change one. Resync makes
// the reconcilers act at once instead of at the next resync.
func Handler(st *store.Store, resync func()) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_cotton/environments", func(w http.ResponseWriter, r *http.Request) {
		envs, err := List(st)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		server.WriteJSON(w, envs)
	})
	set := func(stopped bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			env := r.PathValue("env")
			if err := Set(st, env, stopped); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			resync()
			server.WriteJSON(w, map[string]any{"name": env, "stopped": stopped})
		}
	}
	mux.HandleFunc("POST /_cotton/environments/{env}/stop", set(true))
	mux.HandleFunc("POST /_cotton/environments/{env}/start", set(false))
	return mux
}
