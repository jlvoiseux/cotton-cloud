package console

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func (c *Console) cloudwatchRoutes() {
	c.mux.HandleFunc("GET /cloudwatch", c.handle(c.cloudwatch))
}

var stackServices = []string{"prometheus", "loki", "alertmanager", "grafana"}

var dashboards = []struct{ UID, Title string }{
	{"cotton-clusters", "Clusters"},
	{"cotton-databases", "Databases"},
	{"cotton-storage", "S3 and ECR"},
	{"cotton-cloud", "Cotton Cloud"},
}

type targetHealth struct {
	Job      string
	Up, Down int
	Errors   []string
}

type alert struct {
	Name, Severity, Summary string
	Labels                  map[string]string
	Since                   time.Time
}

type addonRow struct {
	Cluster *store.Object
	Addon   *store.Object // nil: not installed
}

func (c *Console) cloudwatch(r *http.Request) (*page, error) {
	data := map[string]any{"Enabled": c.Observability}
	if !c.Observability {
		return &page{Name: "cloudwatch", Title: "CloudWatch", Nav: "cloudwatch", Data: data}, nil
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

	ctx := r.Context()
	if targets, err := c.targets(ctx); err != nil {
		data["TargetsError"] = err.Error()
	} else {
		data["Targets"] = targets
	}
	if alerts, err := c.alerts(ctx); err != nil {
		data["AlertsError"] = err.Error()
	} else {
		data["Alerts"] = alerts
	}
	var links []map[string]string
	for _, d := range dashboards {
		if u := c.grafanaLink(d.UID, nil); u != "" {
			links = append(links, map[string]string{"Title": d.Title, "URL": u})
		}
	}
	data["Dashboards"] = links
	data["Charts"] = []chart{
		{Title: "CPU by cluster", Query: `sum by (cluster) (rate(container_cpu_usage_seconds_total{container!=""}[5m])) * 100`, Unit: "percent", Legend: "cluster"},
		{Title: "Memory by cluster", Query: `sum by (cluster) (container_memory_working_set_bytes{container!=""})`, Unit: "bytes", Legend: "cluster"},
		{Title: "AWS API requests", Query: `sum by (service) (rate(cotton_api_requests_total[5m]))`, Unit: "/s", Legend: "service"},
		{Title: "Reconcile retries", Query: `sum by (kind) (rate(cotton_reconcile_retries_total[5m]))`, Unit: "/s", Legend: "kind"},
	}
	return &page{Name: "cloudwatch", Title: "CloudWatch", Nav: "cloudwatch", Data: data}, nil
}

// getJSON fetches a JSON document from a regional service.
func (c *Console) getJSON(ctx context.Context, service, path string, v any) error {
	s, ok := regional.Endpoint(c.Store, service)
	if !ok {
		return fmt.Errorf("%s is not running", service)
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	req, _ := http.NewRequestWithContext(ctx, http.MethodGet, s.HostEndpoint+path, nil)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("%s: %s", service, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// targets summarizes Prometheus's scrape targets by job.
func (c *Console) targets(ctx context.Context) ([]targetHealth, error) {
	var out struct {
		Data struct {
			ActiveTargets []struct {
				Labels    map[string]string `json:"labels"`
				Health    string            `json:"health"`
				LastError string            `json:"lastError"`
				ScrapeURL string            `json:"scrapeUrl"`
			} `json:"activeTargets"`
		} `json:"data"`
	}
	if err := c.getJSON(ctx, "prometheus", "/api/v1/targets?state=active", &out); err != nil {
		return nil, err
	}
	byJob := map[string]*targetHealth{}
	for _, t := range out.Data.ActiveTargets {
		job := t.Labels["job"]
		if byJob[job] == nil {
			byJob[job] = &targetHealth{Job: job}
		}
		if t.Health == "up" {
			byJob[job].Up++
		} else {
			byJob[job].Down++
			if t.LastError != "" {
				byJob[job].Errors = append(byJob[job].Errors, t.ScrapeURL+": "+t.LastError)
			}
		}
	}
	var list []targetHealth
	for _, t := range byJob {
		list = append(list, *t)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Job < list[j].Job })
	return list, nil
}

// alerts lists the alerts firing in Alertmanager.
func (c *Console) alerts(ctx context.Context) ([]alert, error) {
	var out []struct {
		Labels      map[string]string `json:"labels"`
		Annotations map[string]string `json:"annotations"`
		StartsAt    time.Time         `json:"startsAt"`
	}
	if err := c.getJSON(ctx, "alertmanager", "/api/v2/alerts?active=true&silenced=false&inhibited=false", &out); err != nil {
		return nil, err
	}
	var list []alert
	for _, a := range out {
		labels := map[string]string{}
		for k, v := range a.Labels {
			if k != "alertname" && k != "severity" {
				labels[k] = v
			}
		}
		list = append(list, alert{
			Name: a.Labels["alertname"], Severity: a.Labels["severity"], Labels: labels,
			Summary: a.Annotations["summary"], Since: a.StartsAt,
		})
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Since.Before(list[j].Since) })
	return list, nil
}
