package console

import (
	"net/http"
	"sort"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/environments"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/usage"
)

func (c *Console) usageRoutes() {
	c.mux.HandleFunc("GET /usage", c.handle(c.usage))
	c.mux.HandleFunc("POST /usage/budget/{line}", c.handle(c.setBudget))
	c.mux.HandleFunc("POST /usage/orphans/delete", c.handle(c.deleteOrphan))
}

func (c *Console) setBudget(r *http.Request) (*page, error) {
	target, err := model.ParseBytes(r.FormValue("target"))
	if err != nil || target <= 0 {
		return nil, badRequest("target %q: give a size such as 40Gi", r.FormValue("target"))
	}
	if err := usage.SetTarget(c.Store, r.PathValue("line"), target); err != nil {
		return nil, badRequest("%v", err)
	}
	return redirect("/usage"), nil
}

func (c *Console) deleteOrphan(r *http.Request) (*page, error) {
	if c.Orphans == nil {
		return nil, notFound("no orphaned storage")
	}
	if err := c.Orphans.Delete(r.Context(), r.FormValue("kind"), r.FormValue("name")); err != nil {
		return nil, badRequest("%v", err)
	}
	return redirect("/usage"), nil
}

// usageGroup is the containers of one cluster, database or the regional
// services, with their totals.
type usageGroup struct {
	Name       string
	Env        string
	Link       string
	Containers []runtime.ContainerStats
	CPUPercent float64
	MemBytes   uint64
}

func (c *Console) usage(r *http.Request) (*page, error) {
	stats, err := c.Docker.Stats(r.Context(), []string{c.Instance + "-", "k3d-" + c.Instance + "-"})
	if err != nil {
		return nil, err
	}
	owners, err := c.containerOwners()
	if err != nil {
		return nil, err
	}
	groups := map[string]*usageGroup{}
	var total, limit uint64
	var cpu float64
	for _, s := range stats {
		o := owners.find(s.Name)
		g := groups[o.Name]
		if g == nil {
			g = &usageGroup{Name: o.Name, Env: o.Env, Link: o.Link}
			groups[o.Name] = g
		}
		g.Containers = append(g.Containers, s)
		g.CPUPercent += s.CPUPercent
		g.MemBytes += s.MemBytes
		total += s.MemBytes
		cpu += s.CPUPercent
		limit = max(limit, s.MemLimit)
	}
	var list []*usageGroup
	for _, g := range groups {
		list = append(list, g)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].MemBytes > list[j].MemBytes })
	data := map[string]any{
		"Groups": list, "Total": total, "Limit": limit, "CPU": cpu,
		"Share": func(b uint64) float64 {
			if limit == 0 {
				return 0
			}
			return float64(b) / float64(limit) * 100
		},
		"Ratio": func(used, target int64) float64 {
			if target <= 0 {
				return 0
			}
			return min(100, float64(used)/float64(target)*100)
		},
	}
	if c.Usage != nil {
		rep := c.Usage.Report()
		data["Report"] = rep
		data["Volumes"] = usage.SortedSizes(rep.Volumes)
		data["Buckets"] = usage.SortedSizes(rep.Buckets)
	}
	if c.Orphans != nil {
		orphans, err := c.Orphans.List(r.Context())
		if err != nil {
			return nil, err
		}
		data["Orphans"] = orphans
	}
	envs, err := environments.List(c.Store)
	if err != nil {
		return nil, err
	}
	data["Envs"] = envs
	return &page{Name: "usage", Title: "Usage", Nav: "usage", Data: data}, nil
}

type owner struct{ Name, Env, Link string }

// owners maps container name prefixes to what they belong to.
type owners []struct {
	prefix string
	owner
}

func (os owners) find(container string) owner {
	best, bestLen := owner{Name: "other"}, 0
	for _, o := range os {
		if strings.HasPrefix(container, o.prefix) && len(o.prefix) > bestLen {
			best, bestLen = o.owner, len(o.prefix)
		}
	}
	return best
}

func (c *Console) containerOwners() (owners, error) {
	var out owners
	add := func(prefix string, o owner) {
		out = append(out, struct {
			prefix string
			owner
		}{prefix, o})
	}
	add(c.Instance+"-", owner{Name: "regional services", Link: "/"})
	clusters, err := c.Store.List(model.KindEKSCluster)
	if err != nil {
		return nil, err
	}
	for _, cl := range clusters {
		o := owner{Name: "cluster " + cl.ID, Env: model.Env(cl.Tags), Link: "/eks/" + cl.ID}
		add("k3d-"+model.K3dClusterName(c.Instance, cl.ID)+"-", o)
		// Node group nodes are named <instance>-<cluster>-<group>-<n>.
		add(model.K3dClusterName(c.Instance, cl.ID)+"-", o)
	}
	for _, k := range databaseKinds {
		dbs, err := c.Store.List(k.Kind)
		if err != nil {
			return nil, err
		}
		svc := map[string]string{"RDS": "rds", "DocumentDB": "docdb", "ElastiCache": "cache"}[k.Service]
		for _, db := range dbs {
			add(model.DBContainerName(c.Instance, svc, db.ID), owner{Name: k.Service + " " + db.ID, Env: model.Env(db.Tags), Link: "/databases/" + db.Kind + "/" + db.ID})
		}
	}
	return out, nil
}
