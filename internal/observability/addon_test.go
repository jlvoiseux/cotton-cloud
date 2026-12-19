package observability

import (
	"strings"
	"testing"
)

func TestAddonObjects(t *testing.T) {
	cfg := AlloyConfig("dev", "prod")
	for _, want := range []string{RemoteWriteURL, LokiPushURL, `cluster = "dev"`, `env     = "prod"`, `otelcol.receiver.otlp "workloads"`, "0.0.0.0:4317"} {
		if !strings.Contains(cfg, want) {
			t.Errorf("alloy config lacks %q", want)
		}
	}
	if n := len(AddonObjects("dev", "prod")); n < 8 {
		t.Errorf("%d objects", n)
	}
}
