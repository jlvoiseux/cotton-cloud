package databases

import (
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// DocumentDB passwords may hold characters a URI reserves.
func TestMongoExporterEscapesCredentials(t *testing.T) {
	e := MongoExporter("db.internal", 27017, "admin", "p@ss:w/rd#?%")
	u, err := url.Parse(strings.TrimPrefix(e.Env[0], "MONGODB_URI="))
	if err != nil {
		t.Fatal(err)
	}
	if pw, _ := u.User.Password(); pw != "p@ss:w/rd#?%" || u.Host != "db.internal:27017" {
		t.Errorf("password %q, host %q", pw, u.Host)
	}
}

func TestEngineMemory(t *testing.T) {
	pg, _ := Postgres("17", "u", "p", "", 5432, 512<<20)
	if got := strings.Join(pg.Cmd, " "); !strings.Contains(got, "shared_buffers=128MB") || !strings.Contains(got, "effective_cache_size=256MB") {
		t.Errorf("postgres cmd = %s", got)
	}
	mg, _ := MongoDB("5.0.0", "u", "p", 27017, 2<<30)
	if got := strings.Join(mg.Cmd, " "); !strings.HasSuffix(got, "--wiredTigerCacheSizeGB 0.5") {
		t.Errorf("mongo cmd = %s", got)
	}
	if MongoCacheGB(1<<30) != 0.25 {
		t.Errorf("small cache = %g", MongoCacheGB(1<<30))
	}
	vk, _ := Valkey("valkey", "8.0", "", 6379, 256<<20, "noeviction")
	if got := strings.Join(vk.Cmd, " "); !strings.Contains(got, "--maxmemory 134217728 --maxmemory-policy noeviction") {
		t.Errorf("valkey cmd = %s", got)
	}
	vk, _ = Valkey("valkey", "8.0", "", 6379, 0, "")
	if strings.Contains(strings.Join(vk.Cmd, " "), "maxmemory") {
		t.Errorf("uncapped valkey cmd = %v", vk.Cmd)
	}
}

// A DocumentDB container in a peered VPC has an address on each network;
// the readiness check asks the first.
func TestMongoReadyWithSeveralAddresses(t *testing.T) {
	bin := t.TempDir()
	stubs := map[string]string{
		"hostname": "#!/bin/sh\necho '172.19.0.13 172.20.0.20 '\n",
		// Answers only for a single, valid host.
		"mongosh": "#!/bin/sh\nwhile [ $# -gt 0 ]; do [ \"$1\" = --host ] && [ \"$2\" = 172.19.0.13 ] && echo 1; shift; done\n",
	}
	for name, body := range stubs {
		if err := os.WriteFile(filepath.Join(bin, name), []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	mg, _ := MongoDB("5.0.0", "u", "p", 27017, 0)
	cmd := exec.Command(mg.Ready[0], mg.Ready[1:]...)
	cmd.Env = []string{"PATH=" + bin + ":/usr/bin:/bin"}
	out, err := cmd.Output()
	if err != nil || strings.TrimSpace(string(out)) != mg.ReadyOutput {
		t.Errorf("ready = %q, %v", out, err)
	}
}
