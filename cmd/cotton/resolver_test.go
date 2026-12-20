package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
)

// One file covers cottoncloud.internal and every zone under it, written
// even with no zones; other zones get their own.
func TestResolverScript(t *testing.T) {
	s, err := resolverScript("cotton", app.DNSInfo{Address: "127.0.0.1:4572", Zones: []string{"dev.cottoncloud.internal", "corp.internal"}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{
		"printf '# cotton-cloud:cotton\\nnameserver 127.0.0.1\\nport 4572\\n' > '/etc/resolver/cottoncloud.internal'",
		"'/etc/resolver/corp.internal'",
		"case \"${f##*/}\" in 'cottoncloud.internal'|'corp.internal') continue ;; esac",
	} {
		if !strings.Contains(s, want) {
			t.Errorf("script lacks %q:\n%s", want, s)
		}
	}
	if strings.Contains(s, "dev.cottoncloud.internal'") {
		t.Errorf("zone under cottoncloud.internal written:\n%s", s)
	}
	s, err = resolverScript("cotton", app.DNSInfo{Address: "127.0.0.1:4572"})
	if err != nil || !strings.Contains(s, "> '/etc/resolver/cottoncloud.internal'") {
		t.Errorf("no zones: %v\n%s", err, s)
	}
}

func TestResolverScriptRefusesShell(t *testing.T) {
	for _, zone := range []string{"x'; rm -rf / #", "a$(id).internal", "../../etc/passwd", "a..b", "Upper.internal"} {
		if s, err := resolverScript("cotton", app.DNSInfo{Address: "127.0.0.1:4572", Zones: []string{zone}}); err == nil {
			t.Errorf("zone %q accepted:\n%s", zone, s)
		}
	}
	if _, err := resolverScript("cotton", app.DNSInfo{Address: "127.0.0.1:53; id", Zones: []string{"a.internal"}}); err == nil {
		t.Error("bad address accepted")
	}
	if _, err := resolverScript("x'; id #", app.DNSInfo{Address: "127.0.0.1:4572", Zones: []string{"a.internal"}}); err == nil {
		t.Error("bad instance accepted")
	}
}

// Zones under real top-level domains, .local and .localhost are left out:
// the Mac would ask Cotton Cloud for real names.
func TestResolverScriptSkipsPublicNames(t *testing.T) {
	ok := []string{"corp.internal", "dev.test", "corp.lan", "internal", "lab.home.arpa"}
	refused := []string{"com", "github.com", "amazonaws.com", "cos.dev", "example.cloud", "printer.local", "app.localhost", "arpa", "in-addr.arpa"}
	s, err := resolverScript("cotton", app.DNSInfo{Address: "127.0.0.1:4572", Zones: append(append([]string{}, ok...), refused...)})
	if err != nil {
		t.Fatal(err)
	}
	for _, z := range ok {
		if !strings.Contains(s, "> '/etc/resolver/"+z+"'") {
			t.Errorf("zone %q not written:\n%s", z, s)
		}
	}
	for _, z := range refused {
		if strings.Contains(s, "> '/etc/resolver/"+z+"'") || !strings.Contains(s, "# Skipped: refusing zone \""+z+"\"") {
			t.Errorf("zone %q not skipped:\n%s", z, s)
		}
	}
}

// The script removes this instance's files for zones that are gone, and
// leaves other files alone. It runs against a copy of /etc/resolver.
func TestResolverScriptRemovesStaleFiles(t *testing.T) {
	dir := t.TempDir()
	write := func(name, content string) {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("corp.internal", "# cotton-cloud:cotton\nnameserver 127.0.0.1\nport 4572\n")
	write("old.internal", "# cotton-cloud:cotton\nnameserver 127.0.0.1\nport 4572\n")
	write("e2e.internal", "# cotton-cloud:cottone2e\nnameserver 127.0.0.1\nport 4600\n")
	write("vpn.corp", "nameserver 10.0.0.1\n")

	run := func(script string) {
		t.Helper()
		script = strings.ReplaceAll(script, "/etc/resolver", dir)
		if out, err := exec.Command("sh", "-c", script).CombinedOutput(); err != nil {
			t.Fatalf("%v: %s\n%s", err, out, script)
		}
	}
	s, err := resolverScript("cotton", app.DNSInfo{Address: "127.0.0.1:4572", Zones: []string{"corp.internal", "new.internal"}})
	if err != nil {
		t.Fatal(err)
	}
	run(s)
	for name, want := range map[string]bool{"corp.internal": true, "new.internal": true, "old.internal": false, "e2e.internal": true, "vpn.corp": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("%s: exists %v, want %v", name, err == nil, want)
		}
	}

	rm, err := resolverRemoveScript("cotton")
	if err != nil {
		t.Fatal(err)
	}
	run(rm)
	for name, want := range map[string]bool{"corp.internal": false, "new.internal": false, "e2e.internal": true, "vpn.corp": true} {
		if _, err := os.Stat(filepath.Join(dir, name)); (err == nil) != want {
			t.Errorf("after remove, %s: exists %v, want %v", name, err == nil, want)
		}
	}
}
