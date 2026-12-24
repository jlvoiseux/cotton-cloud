package observability

import (
	"strings"
	"testing"

	appsv1 "k8s.io/api/apps/v1"
)

func TestAddonObjects(t *testing.T) {
	cfg := AlloyConfig("dev", "prod")
	for _, want := range []string{RemoteWriteURL, LokiPushURL, `cluster = "dev"`, `env     = "prod"`, `otelcol.receiver.otlp "workloads"`, "0.0.0.0:4317"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("alloy config lacks %q", want)
		}
	}
	// Only the kubelet's own series, and what TargetDown needs.
	if !strings.Contains(cfg, "forward_to = [prometheus.relabel.kubelet.receiver]") || !strings.Contains(cfg, `"up|scrape_.+|kubelet_.+"`) {
		t.Error("every k3s series is forwarded")
	}
	for _, o := range AddonObjects("dev", "prod") {
		if d, ok := o.(*appsv1.Deployment); ok && d.Spec.Template.Spec.Containers[0].Resources.Limits.Memory().IsZero() {
			t.Errorf("%s has no memory limit", d.Name)
		}
	}
	if n := len(AddonObjects("dev", "prod")); n < 8 {
		t.Errorf("%d objects", n)
	}
}
