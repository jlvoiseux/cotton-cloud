package main

import (
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
)

func TestResolverScript(t *testing.T) {
	s, err := resolverScript(app.DNSInfo{Address: "127.0.0.1:4572", Zones: []string{"cos.internal", "dev.cos.internal"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"printf 'nameserver 127.0.0.1\\nport 4572\\n' > '/etc/resolver/cos.internal'", "'/etc/resolver/dev.cos.internal'"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
}

func TestResolverScriptRefusesShell(t *testing.T) {
	for _, zone := range []string{"x'; rm -rf / #", "a$(id).internal", "../../etc/passwd", "a..b", "Upper.internal"} {
		if s, err := resolverScript(app.DNSInfo{Address: "127.0.0.1:4572", Zones: []string{zone}}); err == nil {
			t.Errorf("zone %q accepted:\n%s", zone, s)
		}
	}
	if _, err := resolverScript(app.DNSInfo{Address: "127.0.0.1:53; id", Zones: []string{"a.internal"}}); err == nil {
		t.Error("bad address accepted")
	}
}
