// Package environments stops and starts whole environments, like stopping
// EC2 instances: clusters and databases stop with their state kept, to
// leave memory to engine builds, and start again as they were.
//
// An environment is the set of objects tagged with its name (model.Env).
// Its stopped flag is a record in the store; reconcilers check it and
// converge to stopped or running.
package environments

import (
	"encoding/json"
	"net/http"
	"sort"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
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
	// BringUp is how long its objects took to converge, from the first
	// one's creation to the last one's first convergence; 0 while some
	// object has never converged.
	BringUp time.Duration `json:"bringUpNanos"`
}

// BringUp measures an environment's bring-up from its objects' events:
// the time from the first object created to the last one converged, and
// whether every object has converged.
func BringUp(st *store.Store, env string) (time.Duration, bool, error) {
	objs, err := st.ListAll()
	if err != nil {
		return 0, false, err
	}
	var first, last time.Time
	n := 0
	for _, o := range objs {
		if model.Env(o.Tags) != env || o.Kind == model.KindEnvironment {
			continue
		}
		n++
		if first.IsZero() || o.CreatedAt.Before(first) {
			first = o.CreatedAt
		}
		events, err := st.Events(store.EventFilter{Kind: o.Kind, ID: o.ID, Limit: 1000})
		if err != nil {
			return 0, false, err
		}
		var converged time.Time
		for _, e := range events { // newest first: keep the earliest
			if e.Reason == "Converged" && !e.Time.Before(o.CreatedAt) {
				converged = e.Time
			}
		}
		if converged.IsZero() {
			return 0, false, nil
		}
		if converged.After(last) {
			last = converged
		}
	}
	if n == 0 {
		return 0, false, nil
	}
	return last.Sub(first), true, nil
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
		get(o.ID).Stopped = spec.Stopped
	}
	var out []Environment
	for _, e := range envs {
		if d, ok, err := BringUp(st, e.Name); err == nil && ok {
			e.BringUp = d
		}
		sort.Strings(e.Clusters)
		sort.Strings(e.Databases)
		out = append(out, *e)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// Set stops or starts an environment.
func Set(st *store.Store, env string, stopped bool) error {
	_, err := st.Get(model.KindEnvironment, env)
	exists := err == nil
	switch {
	case !stopped:
		// Running is the default: a started environment leaves no record,
		// so destroying everything leaves nothing behind.
		if exists {
			if err := st.Remove(model.KindEnvironment, env); err != nil {
				return err
			}
		}
	case exists:
		if err := st.UpdateSpec(model.KindEnvironment, env, model.EnvironmentSpec{Stopped: true}); err != nil {
			return err
		}
	default:
		if _, err := st.Create(model.KindEnvironment, env, "", model.EnvironmentSpec{Stopped: true}, nil); err != nil {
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
		writeJSON(w, envs)
	})
	set := func(stopped bool) http.HandlerFunc {
		return func(w http.ResponseWriter, r *http.Request) {
			env := r.PathValue("env")
			if err := Set(st, env, stopped); err != nil {
				http.Error(w, err.Error(), http.StatusInternalServerError)
				return
			}
			resync()
			writeJSON(w, map[string]any{"name": env, "stopped": stopped})
		}
	}
	mux.HandleFunc("POST /_cotton/environments/{env}/stop", set(true))
	mux.HandleFunc("POST /_cotton/environments/{env}/start", set(false))
	return mux
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json")
	json.NewEncoder(w).Encode(v)
}
