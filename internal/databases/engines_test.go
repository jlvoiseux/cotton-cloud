package databases

import (
	"net/url"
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
