// Package metrics is Cotton Cloud's own instrumentation, served at
// /_cotton/metrics and scraped by the regional Prometheus.
package metrics

import (
	"net/http"

	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/collectors"
	"github.com/prometheus/client_golang/prometheus/promhttp"
)

// Registry holds Cotton Cloud's metrics, apart from the default registry
// that libraries register into. It is shared by every App in a process.
var Registry = prometheus.NewRegistry()

var (
	APIRequests = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "cotton_api_requests_total",
		Help: "AWS API requests, by service, operation and HTTP status.",
	}, []string{"service", "operation", "code"})

	ReconcilePasses = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "cotton_reconcile_passes_total",
		Help: "Reconcile passes, by kind and result (active, pending, error, deleted).",
	}, []string{"kind", "result"})

	ReconcileDuration = prometheus.NewHistogramVec(prometheus.HistogramOpts{
		Name:    "cotton_reconcile_duration_seconds",
		Help:    "Duration of reconcile passes, by kind.",
		Buckets: []float64{0.01, 0.05, 0.1, 0.5, 1, 5, 15, 30, 60, 180},
	}, []string{"kind"})

	ReconcileRetries = prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "cotton_reconcile_retries_total",
		Help: "Passes scheduled again after an error, by kind.",
	}, []string{"kind"})
)

func init() {
	Registry.MustRegister(APIRequests, ReconcilePasses, ReconcileDuration, ReconcileRetries,
		collectors.NewGoCollector(), collectors.NewProcessCollector(collectors.ProcessCollectorOpts{}))
}

// Handler serves the registry in the Prometheus text format.
func Handler() http.Handler {
	return promhttp.HandlerFor(Registry, promhttp.HandlerOpts{})
}
