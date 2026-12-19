package main

import (
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/app"
)

func TestResolverScript(t *testing.T) {
	s := resolverScript(app.DNSInfo{Address: "127.0.0.1:4572", Zones: []string{"cos.internal", "dev.cos.internal"}})
	for _, want := range []string{"printf 'nameserver 127.0.0.1\\nport 4572\\n' > /etc/resolver/cos.internal", "/etc/resolver/dev.cos.internal"} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
}
