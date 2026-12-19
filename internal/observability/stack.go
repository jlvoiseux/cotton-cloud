// Package observability is the "CloudWatch" service: a regional Prometheus,
// Loki, Alertmanager and Grafana run as regional services, exporters next
// to managed databases, and a per-cluster add-on that ships metrics and
// logs to them. Cotton Cloud stores no metrics or logs itself; it writes the
// stack's configuration and its scrape targets.
package observability

import (
	"crypto/sha256"
	"embed"
	"encoding/hex"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"github.com/jlvoiseux/cotton_cloud/internal/regional"
)

// Images are pinned; each was checked on arm64.
const (
	ImagePrometheus   = "prom/prometheus:v3.5.0"
	ImageLoki         = "grafana/loki:3.5.3"
	ImageAlertmanager = "prom/alertmanager:v0.28.1"
	ImageGrafana      = "grafana/grafana:12.1.1"
)

// Hostnames of the stack on every VPC network, which pods and exporters use.
const (
	PrometheusHost   = "prometheus.cotton.internal"
	LokiHost         = "loki.cotton.internal"
	AlertmanagerHost = "alertmanager.cotton.internal"
	GrafanaHost      = "grafana.cotton.internal"
)

// RemoteWriteURL and LokiPushURL are where cluster add-ons ship to.
var (
	RemoteWriteURL = "http://" + PrometheusHost + ":9090/api/v1/write"
	LokiPushURL    = "http://" + LokiHost + ":3100/loki/api/v1/push"
)

//go:embed dashboards/*.json
var dashboards embed.FS

// Stack is the instance's observability stack.
type Stack struct {
	Instance string
	// Dir holds the generated configuration, mounted into the containers.
	Dir         string
	GrafanaPort int
}

// Services are the stack's regional services. Config is the hash of the
// generated configuration: a change recreates the containers.
func (s *Stack) Services(configHash string) map[string]regional.Service {
	vol := func(name string) string { return s.Instance + "-" + name + "-data" }
	env := []string{"COTTON_CONFIG_HASH=" + configHash}
	return map[string]regional.Service{
		"prometheus": {
			Name:  "prometheus",
			Image: ImagePrometheus,
			Cmd: []string{"--config.file=/etc/prometheus/prometheus.yml", "--storage.tsdb.path=/prometheus",
				"--storage.tsdb.retention.time=7d", "--web.enable-remote-write-receiver", "--web.enable-lifecycle"},
			Env:           env,
			ContainerPort: 9090,
			Hostname:      PrometheusHost,
			ProbePath:     "/-/ready",
			Mounts:        []string{filepath.Join(s.Dir, "prometheus") + ":/etc/prometheus:ro", vol("prometheus") + ":/prometheus"},
		},
		"loki": {
			Name:          "loki",
			Image:         ImageLoki,
			Cmd:           []string{"-config.file=/etc/loki/local-config.yaml"},
			Env:           env,
			ContainerPort: 3100,
			Hostname:      LokiHost,
			ProbePath:     "/ready",
			Mounts:        []string{vol("loki") + ":/loki"},
		},
		"alertmanager": {
			Name:          "alertmanager",
			Image:         ImageAlertmanager,
			Cmd:           []string{"--config.file=/etc/alertmanager/alertmanager.yml", "--storage.path=/alertmanager"},
			Env:           env,
			ContainerPort: 9093,
			Hostname:      AlertmanagerHost,
			ProbePath:     "/-/ready",
			Mounts:        []string{filepath.Join(s.Dir, "alertmanager") + ":/etc/alertmanager:ro", vol("alertmanager") + ":/alertmanager"},
		},
		"grafana": {
			Name:  "grafana",
			Image: ImageGrafana,
			Env: append([]string{
				// The console of a local machine: anonymous admin, no login.
				"GF_AUTH_ANONYMOUS_ENABLED=true",
				"GF_AUTH_ANONYMOUS_ORG_ROLE=Admin",
				"GF_AUTH_DISABLE_LOGIN_FORM=true",
				"GF_ANALYTICS_REPORTING_ENABLED=false",
				"GF_ANALYTICS_CHECK_FOR_UPDATES=false",
				"GF_NEWS_NEWS_FEED_ENABLED=false",
			}, env...),
			ContainerPort: 3000,
			HostPort:      s.GrafanaPort,
			Hostname:      GrafanaHost,
			ProbePath:     "/api/health",
			Mounts: []string{
				filepath.Join(s.Dir, "grafana", "provisioning") + ":/etc/grafana/provisioning:ro",
				filepath.Join(s.Dir, "grafana", "dashboards") + ":/etc/grafana/dashboards:ro",
				vol("grafana") + ":/var/lib/grafana",
			},
		},
	}
}

// WriteConfig writes the stack's configuration for an API on apiPort (on
// the host) and returns its hash.
func (s *Stack) WriteConfig(apiPort string) (string, error) {
	files := map[string]string{
		"prometheus/prometheus.yml":                   prometheusConfig(apiPort),
		"prometheus/rules/platform.yml":               platformRules,
		"alertmanager/alertmanager.yml":               alertmanagerConfig,
		"grafana/provisioning/datasources/cotton.yml": grafanaDatasources,
		"grafana/provisioning/dashboards/cotton.yml":  grafanaDashboardProvider,
	}
	entries, err := fs.ReadDir(dashboards, "dashboards")
	if err != nil {
		return "", err
	}
	for _, e := range entries {
		b, err := dashboards.ReadFile("dashboards/" + e.Name())
		if err != nil {
			return "", err
		}
		files["grafana/dashboards/"+e.Name()] = string(b)
	}
	names := make([]string, 0, len(files))
	for name := range files {
		names = append(names, name)
	}
	sort.Strings(names)
	h := sha256.New()
	for _, name := range names {
		if err := writeFile(filepath.Join(s.Dir, name), files[name]); err != nil {
			return "", err
		}
		fmt.Fprintf(h, "%s\n%s\n", name, files[name])
	}
	// Targets are rewritten as databases come and go; Prometheus rereads
	// them on its own.
	if err := os.MkdirAll(filepath.Join(s.Dir, "prometheus", "targets"), 0o755); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)[:8]), nil
}

// writeFile replaces a file atomically, so a container never reads half of
// it.
func writeFile(path, content string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

func prometheusConfig(apiPort string) string {
	return fmt.Sprintf(`# Generated by Cotton Cloud.
global:
  scrape_interval: 15s
  evaluation_interval: 15s

alerting:
  alertmanagers:
    - static_configs:
        - targets: ["%[2]s:9093"]

rule_files:
  - /etc/prometheus/rules/*.yml

scrape_configs:
  - job_name: cotton
    metrics_path: /_cotton/metrics
    static_configs:
      - targets: ["host.docker.internal:%[1]s"]
  - job_name: s3
    static_configs:
      - targets: ["s3.cotton.internal:9327"]
  - job_name: ecr
    static_configs:
      - targets: ["registry.cotton.internal:5001"]
  - job_name: observability
    static_configs:
      - targets: ["localhost:9090", "%[2]s:9093", "%[3]s:3100", "%[4]s:3000"]
  # Exporters of managed databases, written by Cotton Cloud.
  - job_name: databases
    file_sd_configs:
      - files: ["/etc/prometheus/targets/*.json"]
`, apiPort, AlertmanagerHost, LokiHost, GrafanaHost)
}

const platformRules = `# Generated by Cotton Cloud: alerts on the platform itself. Game alerts are
# managed with OpenTofu's Grafana provider.
groups:
  - name: platform
    rules:
      - alert: TargetDown
        expr: up == 0
        for: 5m
        labels: {severity: warning}
        annotations:
          summary: "{{ $labels.job }} target {{ $labels.instance }} is down"
      - alert: DatabaseDown
        expr: pg_up == 0 or redis_up == 0 or mongodb_up == 0
        for: 2m
        labels: {severity: critical}
        annotations:
          summary: "{{ $labels.service }} database {{ $labels.db }} is not answering its exporter"
      - alert: ReconcileErrors
        expr: sum by (kind) (rate(cotton_reconcile_retries_total[5m])) > 0
        for: 10m
        labels: {severity: warning}
        annotations:
          summary: "Cotton Cloud keeps failing to reconcile {{ $labels.kind }} objects"
      - alert: CottonBudgetExceeded
        expr: cotton_budget_used_bytes > on (line) cotton_budget_target_bytes
        for: 10m
        labels: {severity: warning}
        annotations:
          summary: "budget line {{ $labels.line }} is over its target (see the console's Usage page)"
      - alert: CottonVMDiskFilling
        expr: cotton_vm_bytes{what="disk_used"} / on () cotton_vm_bytes{what="disk_size"} > 0.85
        for: 10m
        labels: {severity: critical}
        annotations:
          summary: "the Docker VM's disk is over 85% full"
`

const alertmanagerConfig = `# Generated by Cotton Cloud. Alerts are listed in Alertmanager, Grafana and
# the console; no notifications leave the machine.
route:
  receiver: local
  group_by: [alertname, cluster, env]
receivers:
  - name: local
`

const grafanaDatasources = `apiVersion: 1
datasources:
  - name: Prometheus
    uid: prometheus
    type: prometheus
    access: proxy
    url: http://` + PrometheusHost + `:9090
    isDefault: true
  - name: Loki
    uid: loki
    type: loki
    access: proxy
    url: http://` + LokiHost + `:3100
  - name: Alertmanager
    uid: alertmanager
    type: alertmanager
    access: proxy
    url: http://` + AlertmanagerHost + `:9093
    jsonData:
      implementation: prometheus
`

const grafanaDashboardProvider = `apiVersion: 1
providers:
  - name: cotton
    folder: Platform
    type: file
    allowUiUpdates: false
    options:
      path: /etc/grafana/dashboards
`
