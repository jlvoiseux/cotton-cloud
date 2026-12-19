//go:build e2e

package e2e

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/app"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
)

// Milestone 8: the regional stack scrapes Cotton Cloud and the database
// exporters, and the cluster add-on ships node metrics and pod logs, all
// visible through Grafana.
func TestObservability(t *testing.T) {
	h := startWith(t, func(c *app.Config) { c.Observability = true })
	grafana, ok := regional.Endpoint(h.app.Store, "grafana")
	if !ok {
		t.Fatal("grafana is not running")
	}
	get := func(path string, v any) error {
		resp, err := http.Get(grafana.HostEndpoint + path)
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		if resp.StatusCode != http.StatusOK {
			return fmt.Errorf("%s: %s: %s", path, resp.Status, b)
		}
		return json.Unmarshal(b, v)
	}
	// promCount is the number of series a PromQL query returns, through
	// Grafana's datasource proxy.
	promCount := func(query string) int {
		var out struct {
			Data struct {
				Result []json.RawMessage `json:"result"`
			} `json:"data"`
		}
		if err := get("/api/datasources/proxy/uid/prometheus/api/v1/query?query="+url.QueryEscape(query), &out); err != nil {
			t.Logf("query %s: %v", query, err)
			return 0
		}
		return len(out.Data.Result)
	}

	var health struct {
		Database string `json:"database"`
	}
	if err := get("/api/health", &health); err != nil || health.Database != "ok" {
		t.Fatalf("grafana health: %+v, %v", health, err)
	}
	h.waitFor("Cotton Cloud scraped", 2*time.Minute, func() bool { return promCount(`up{job="cotton"} == 1`) == 1 })

	dir := h.copyStack("tests/e2e/testdata/observability")
	h.tofu(dir, "init")
	h.tofu(dir, "apply", "-auto-approve")
	h.requireNoChanges(dir)

	h.waitFor("postgres exporter scraped", 2*time.Minute, func() bool {
		return promCount(`pg_up{service="rds",env="e2e"} == 1`) == 1
	})
	h.waitFor("cAdvisor metrics from the cluster", 3*time.Minute, func() bool {
		return promCount(`container_cpu_usage_seconds_total{cluster="e2e",env="e2e"}`) > 0
	})
	h.waitFor("kube-state-metrics from the cluster", 2*time.Minute, func() bool {
		return promCount(`kube_node_info{cluster="e2e"}`) > 0
	})
	h.waitFor("pod logs in Loki", 3*time.Minute, func() bool {
		var out struct {
			Data struct {
				Result []json.RawMessage `json:"result"`
			} `json:"data"`
		}
		q := url.Values{
			"query": {`{cluster="e2e"}`},
			"start": {strconv.FormatInt(time.Now().Add(-15*time.Minute).UnixNano(), 10)},
			"limit": {"1"},
		}
		if err := get("/api/datasources/proxy/uid/loki/loki/api/v1/query_range?"+q.Encode(), &out); err != nil {
			t.Logf("loki: %v", err)
			return false
		}
		return len(out.Data.Result) > 0
	})

	h.tofu(dir, "destroy", "-auto-approve")
	if objs := h.managedObjects(model.KindEKSAddon, model.KindEKSCluster, model.KindDBInstance); len(objs) != 0 {
		t.Errorf("left: %v", objs)
	}
}
