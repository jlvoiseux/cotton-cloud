// Package databases runs managed databases as containers on their VPC's
// Docker network: RDS Postgres, DocumentDB (MongoDB) and ElastiCache
// (Valkey). The engines do the work; Cotton Cloud only starts them, waits
// for them to answer, and reports their endpoints.
package databases

import (
	"encoding/json"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strconv"
	"strings"
)

// Engine is how to run one database engine.
type Engine struct {
	Image    string
	Cmd      []string
	Env      []string
	Port     int    // in the container, also the reported endpoint port
	DataPath string // mounted from the database's volume
	// Ready runs in the container; the database is available once it exits
	// 0 (and prints ReadyOutput, if set).
	Ready       []string
	ReadyOutput string
	// SetPassword, if set, is the command that sets the master password to
	// the engine's, run in the container while the database may still hold
	// old, the password before.
	SetPassword func(old string) []string
}

// Images are pinned to major versions; all publish arm64 builds.
var postgresMajors = map[string]bool{"14": true, "15": true, "16": true, "17": true}

// DefaultPostgresVersion is reported when CreateDBInstance names none.
const DefaultPostgresVersion = "17.6"

// Postgres runs an RDS for PostgreSQL instance. version is "17" or "17.6":
// the major version picks the image.
//
// memory is the container's cap (0: none): shared_buffers gets a quarter of
// it and effective_cache_size half, as RDS's default parameter groups do
// with the instance's memory.
func Postgres(version, user, password, dbName string, port int, memory int64) (Engine, error) {
	major, _, _ := strings.Cut(version, ".")
	if !postgresMajors[major] {
		return Engine{}, fmt.Errorf("unsupported postgres engine version %q (supported: 14 to 17)", version)
	}
	env := []string{"POSTGRES_USER=" + user, "POSTGRES_PASSWORD=" + password}
	if dbName != "" {
		env = append(env, "POSTGRES_DB="+dbName)
	}
	p := strconv.Itoa(port)
	return Engine{
		Image:    "postgres:" + major + "-alpine",
		Cmd:      append([]string{"postgres", "-p", p}, postgresMemory(memory)...),
		Env:      env,
		Port:     port,
		DataPath: "/var/lib/postgresql/data",
		// During initialization Postgres listens on its socket only, so a
		// TCP check passes only once the real server is up.
		Ready: []string{"pg_isready", "-h", "127.0.0.1", "-p", p, "-U", user},
		// The socket trusts local users: the old password is not needed.
		SetPassword: func(string) []string {
			return []string{"psql", "-p", p, "-U", user, "-d", "postgres", "-v", "ON_ERROR_STOP=1", "-qc",
				"ALTER ROLE " + quoteIdent(user) + " PASSWORD " + quoteLiteral(password)}
		},
	}, nil
}

// DefaultDocDBVersion is reported when CreateDBCluster names none.
const DefaultDocDBVersion = "5.0.0"

// MongoDB runs a DocumentDB cluster. Every DocumentDB version runs on
// MongoDB 7, a superset of the API DocumentDB emulates.
//
// With a memory cap, WiredTiger's cache gets what mongod would take of a
// machine that size: half of (memory - 1 GiB), at least 0.25 GB. Without
// one mongod sizes it from the VM's memory, half of which it would take.
func MongoDB(version, user, password string, port int, memory int64) (Engine, error) {
	switch major, _, _ := strings.Cut(version, "."); major {
	case "3", "4", "5", "8":
	default:
		return Engine{}, fmt.Errorf("unsupported docdb engine version %q", version)
	}
	p := strconv.Itoa(port)
	return Engine{
		Image:    "mongo:7",
		Cmd:      append([]string{"mongod", "--bind_ip_all", "--port", p}, mongoMemory(memory)...),
		Env:      []string{"MONGO_INITDB_ROOT_USERNAME=" + user, "MONGO_INITDB_ROOT_PASSWORD=" + password},
		Port:     port,
		DataPath: "/data/db",
		// The initialization server listens on 127.0.0.1 only: ask the
		// container's own address, which answers once the real one is up
		// (the first one: a peered VPC gives the container more).
		Ready:       []string{"sh", "-c", `mongosh --quiet --host "$(hostname -i | cut -d' ' -f1)" --port ` + p + ` --eval 'db.adminCommand({ping: 1}).ok'`},
		ReadyOutput: "1",
		SetPassword: func(old string) []string {
			return []string{"mongosh", "--quiet", "--port", p, "-u", user, "-p", old, "--authenticationDatabase", "admin",
				"--eval", "db.getSiblingDB('admin').changeUserPassword(" + jsString(user) + ", " + jsString(password) + ")"}
		},
	}, nil
}

func quoteIdent(s string) string   { return `"` + strings.ReplaceAll(s, `"`, `""`) + `"` }
func quoteLiteral(s string) string { return "'" + strings.ReplaceAll(s, "'", "''") + "'" }

// jsString is s as a JavaScript string literal (JSON's is one).
func jsString(s string) string {
	b, _ := json.Marshal(s)
	return string(b)
}

// DefaultValkeyVersion and DefaultRedisVersion are reported when
// CreateReplicationGroup names none.
const (
	DefaultValkeyVersion = "8.0"
	DefaultRedisVersion  = "7.1"
)

var evictionPolicies = []string{"volatile-lru", "allkeys-lru", "volatile-lfu", "allkeys-lfu",
	"volatile-random", "allkeys-random", "volatile-ttl", "noeviction"}

// Valkey runs an ElastiCache replication group, for both engines: Redis OSS
// versions run on Valkey 7.2, which is compatible with them.
//
// With a memory cap, maxmemory is half of it (the rest is Valkey's own
// overhead, the append-only file's rewrites and fragmentation), with
// ElastiCache's default eviction policy unless policy names another.
func Valkey(engine, version, authToken string, port int, memory int64, policy string) (Engine, error) {
	tag := ""
	switch major, _, _ := strings.Cut(version, "."); {
	case engine == "valkey" && (major == "8" || version == ""):
		tag = "8-alpine"
	case engine == "valkey" && major == "7":
		tag = "7.2-alpine"
	case engine == "redis" && (major == "6" || major == "7" || version == ""):
		tag = "7.2-alpine"
	default:
		return Engine{}, fmt.Errorf("unsupported %s engine version %q", engine, version)
	}
	if policy == "" {
		policy = "volatile-lru"
	}
	if !slices.Contains(evictionPolicies, policy) {
		return Engine{}, fmt.Errorf("unknown maxmemory policy %q (known: %s)", policy, strings.Join(evictionPolicies, ", "))
	}
	p := strconv.Itoa(port)
	cmd := []string{"valkey-server", "--port", p, "--appendonly", "yes"}
	if memory > 0 {
		cmd = append(cmd, "--maxmemory", strconv.FormatInt(memory/2, 10), "--maxmemory-policy", policy)
	}
	ready := []string{"valkey-cli", "-p", p}
	if authToken != "" {
		cmd = append(cmd, "--requirepass", authToken)
		ready = append(ready, "--no-auth-warning", "-a", authToken)
	}
	return Engine{
		Image:       "valkey/valkey:" + tag,
		Cmd:         cmd,
		Port:        port,
		DataPath:    "/data",
		Ready:       append(ready, "ping"),
		ReadyOutput: "PONG",
	}, nil
}

func postgresMemory(memory int64) []string {
	if memory <= 0 {
		return nil
	}
	mb := memory >> 20
	return []string{"-c", fmt.Sprintf("shared_buffers=%dMB", max(16, mb/4)), "-c", fmt.Sprintf("effective_cache_size=%dMB", max(32, mb/2))}
}

// MongoCacheGB is WiredTiger's cache for a memory cap.
func MongoCacheGB(memory int64) float64 {
	gb := (float64(memory) - float64(1<<30)) / 2 / float64(1<<30)
	return max(0.25, math.Round(gb*100)/100)
}

func mongoMemory(memory int64) []string {
	if memory <= 0 {
		return nil
	}
	return []string{"--wiredTigerCacheSizeGB", strconv.FormatFloat(MongoCacheGB(memory), 'f', -1, 64)}
}

// Exporter is a Prometheus exporter run next to a database, on its VPC
// network.
type Exporter struct {
	Image string
	Cmd   []string
	Env   []string
	Port  int
}

func PostgresExporter(address string, port int, user, password string) *Exporter {
	return &Exporter{
		Image: "quay.io/prometheuscommunity/postgres-exporter:v0.17.1",
		Env: []string{
			fmt.Sprintf("DATA_SOURCE_URI=%s:%d/postgres?sslmode=disable", address, port),
			"DATA_SOURCE_USER=" + user, "DATA_SOURCE_PASS=" + password,
		},
		Port: 9187,
	}
}

func ValkeyExporter(address string, port int, authToken string) *Exporter {
	env := []string{fmt.Sprintf("REDIS_ADDR=redis://%s:%d", address, port)}
	if authToken != "" {
		env = append(env, "REDIS_PASSWORD="+authToken)
	}
	return &Exporter{Image: "oliver006/redis_exporter:v1.75.0", Env: env, Port: 9121}
}

func MongoExporter(address string, port int, user, password string) *Exporter {
	return &Exporter{
		Image: "percona/mongodb_exporter:0.47.0",
		Cmd:   []string{"--collect-all", "--compatible-mode"},
		Env: []string{"MONGODB_URI=" + (&url.URL{
			Scheme: "mongodb", User: url.UserPassword(user, password),
			Host: fmt.Sprintf("%s:%d", address, port), Path: "/admin",
		}).String()},
		Port: 9216,
	}
}
