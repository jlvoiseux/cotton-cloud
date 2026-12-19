package console

import (
	"net/http"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func (c *Console) monitoringRoutes() {
	c.mux.HandleFunc("GET /monitoring", c.handle(c.monitoring))
}

var stackServices = []string{"prometheus", "loki", "alertmanager", "grafana"}

var dashboards = []struct{ UID, Title string }{
	{"cotton-clusters", "Clusters"},
	{"cotton-databases", "Databases"},
	{"cotton-storage", "S3 and ECR"},
	{"cotton-cloud", "Cotton Cloud"},
}

type addonRow struct {
	Cluster *store.Object
	Addon   *store.Object // nil: not installed
}

// monitoring shows the Prometheus, Loki, Alertmanager and Grafana stack:
// its services, what each cluster ships to it, and links to its UIs.
func (c *Console) monitoring(r *http.Request) (*page, error) {
	p := &page{Name: "monitoring", Title: "Monitoring", Nav: "monitoring"}
	data := map[string]any{"Enabled": c.Observability, "Headlamp": c.headlampURL()}
	p.Data = data
	if !c.Observability {
		return p, nil
	}
	services, err := c.regionalServices()
	if err != nil {
		return nil, err
	}
	var stack []regionalService
	for _, s := range services {
		for _, name := range stackServices {
			if s.Name == name {
				stack = append(stack, s)
			}
		}
	}
	data["Stack"] = stack

	clusters, err := c.Store.List(model.KindEKSCluster)
	if err != nil {
		return nil, err
	}
	var addons []addonRow
	for _, cl := range clusters {
		row := addonRow{Cluster: cl}
		if a, err := c.Store.Get(model.KindEKSAddon, cl.ID+"/"+model.AddonObservability); err == nil {
			row.Addon = a
		}
		addons = append(addons, row)
	}
	data["Addons"] = addons

	var links []map[string]string
	for _, d := range dashboards {
		if u := c.grafanaLink(d.UID, nil); u != "" {
			links = append(links, map[string]string{"Title": d.Title, "URL": u})
		}
	}
	data["Dashboards"] = links
	if am, ok := regional.Endpoint(c.Store, "alertmanager"); ok {
		data["Alertmanager"] = am.HostEndpoint
	}
	return p, nil
}
