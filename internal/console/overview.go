package console

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"

	"github.com/jlvoiseux/cotton_cloud/internal/environments"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/observability"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// environment groups what carries one env tag.
type environment struct {
	Name      string
	Tagged    bool // false for the untagged leftovers, which cannot be stopped
	Stopped   bool
	Clusters  []*store.Object
	Databases []*store.Object
	VPCs      []*store.Object
	Problems  int // objects failed or pending
}

type regionalService struct {
	Name   string
	Object *store.Object
	Status regional.Status
}

// databaseKinds are the kinds the Databases page lists, with their service
// labels.
var databaseKinds = []struct{ Kind, Service string }{
	{model.KindDBInstance, "RDS"},
	{model.KindDBCluster, "DocumentDB"},
	{model.KindCacheReplicationGroup, "ElastiCache"},
}

func (c *Console) overview(r *http.Request) (*page, error) {
	envs := map[string]*environment{}
	get := func(name string) *environment {
		tagged := name != ""
		if !tagged {
			name = "(no env tag)"
		}
		if envs[name] == nil {
			envs[name] = &environment{Name: name, Tagged: tagged}
		}
		return envs[name]
	}
	add := func(kind string, put func(*environment, *store.Object)) error {
		objs, err := c.Store.List(kind)
		if err != nil {
			return err
		}
		for _, o := range objs {
			e := get(observability.Env(o.Tags))
			put(e, o)
			if o.Phase == store.PhaseFailed {
				e.Problems++
			}
		}
		return nil
	}
	if err := add(model.KindEKSCluster, func(e *environment, o *store.Object) { e.Clusters = append(e.Clusters, o) }); err != nil {
		return nil, err
	}
	for _, k := range databaseKinds {
		if err := add(k.Kind, func(e *environment, o *store.Object) { e.Databases = append(e.Databases, o) }); err != nil {
			return nil, err
		}
	}
	if err := add(model.KindVPC, func(e *environment, o *store.Object) { e.VPCs = append(e.VPCs, o) }); err != nil {
		return nil, err
	}
	states, err := environments.List(c.Store)
	if err != nil {
		return nil, err
	}
	for _, s := range states {
		if e := envs[s.Name]; e != nil {
			e.Stopped = s.Stopped
		}
	}
	var list []*environment
	for _, e := range envs {
		list = append(list, e)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Name < list[j].Name })

	services, err := c.regionalServices()
	if err != nil {
		return nil, err
	}
	warnings, err := c.Store.Events(store.EventFilter{Type: store.EventWarning, Limit: 10})
	if err != nil {
		return nil, err
	}
	return &page{Name: "overview", Title: "Overview", Data: map[string]any{
		"Envs": list, "Services": services, "Warnings": warnings,
	}}, nil
}

func (c *Console) regionalServices() ([]regionalService, error) {
	objs, err := c.Store.List(regional.Kind)
	if err != nil {
		return nil, err
	}
	var out []regionalService
	for _, o := range objs {
		var s regional.Status
		o.DecodeStatus(&s)
		out = append(out, regionalService{Name: o.ID, Object: o, Status: s})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (c *Console) events(r *http.Request) (*page, error) {
	q := r.URL.Query()
	f := store.EventFilter{Kind: q.Get("kind"), ID: q.Get("id"), Type: q.Get("type"), Limit: 300}
	events, err := c.Store.Events(f)
	if err != nil {
		return nil, err
	}
	return &page{Name: "events", Title: "Events", Nav: "events", Data: map[string]any{
		"Events": events, "Filter": f,
	}}, nil
}

// setEnvironment stops or starts an environment through the API, as
// `cotton stop` does.
func (c *Console) setEnvironment(r *http.Request) (*page, error) {
	env, action := r.PathValue("env"), r.PathValue("action")
	if action != "stop" && action != "start" {
		return nil, notFound("no action %s", action)
	}
	resp, err := http.Post(c.APIURL()+"/_cotton/environments/"+url.PathEscape(env)+"/"+action, "", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		b, _ := io.ReadAll(resp.Body)
		return nil, fmt.Errorf("%s %s: %s", action, env, b)
	}
	return redirect("/"), nil
}
