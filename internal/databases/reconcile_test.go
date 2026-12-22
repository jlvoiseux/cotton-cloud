package databases

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/environments"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func TestDatabaseContainer(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	ctx := context.Background()
	docker := runtime.NewFakeDocker()
	st.Create(model.KindVPC, "vpc-1", "", model.VPCSpec{}, nil)
	o, _ := st.Create(model.KindCacheReplicationGroup, "cache", "", model.CacheReplicationGroupSpec{}, nil)
	engine, err := Valkey("valkey", "8.0", "secret", 6379, 0, "")
	if err != nil {
		t.Fatal(err)
	}
	r := &Reconciler{Instance: "t", Store: st, Docker: docker, Desired: func(*store.Object) (Desired, error) {
		return Desired{VPCID: "vpc-1", Service: "cache", Engine: engine}, nil
	}}

	if out, err := r.Reconcile(ctx, o); err != nil || out.Phase != store.PhasePending {
		t.Fatalf("before the VPC is active: %+v, %v", out, err)
	}
	st.UpdateStatus(model.KindVPC, "vpc-1", store.StatusUpdate{Phase: store.PhaseActive})
	docker.EnsureNetwork(ctx, "t-vpc-1", nil)

	// Not answering yet: pending.
	docker.ExecExit = 1
	if out, err := r.Reconcile(ctx, o); err != nil || out.Phase != store.PhasePending {
		t.Fatalf("not ready: %+v, %v", out, err)
	}
	docker.ExecExit = 0
	out, err := r.Reconcile(ctx, o)
	if err != nil {
		t.Fatal(err)
	}
	// The fake prints nothing, so ReadyOutput (PONG) is not seen.
	if out.Phase != store.PhasePending {
		t.Fatalf("ready output not checked: %+v", out)
	}
	engine.ReadyOutput = ""
	if out, err = r.Reconcile(ctx, o); err != nil || out.Phase != "" {
		t.Fatalf("ready: %+v, %v", out, err)
	}
	status := out.Status.(model.DBStatus)
	if status.Address != "cache.cache.cotton.internal" || status.Port != 6379 || status.HostPort == 0 {
		t.Errorf("status = %+v", status)
	}
	c := docker.Containers["t-cache-cache"]
	if c == nil || c.Spec.Network != "t-vpc-1" || c.Spec.Aliases[0] != status.Address || c.Spec.Mounts[0] != "t-cache-cache-data:/data" {
		t.Fatalf("container = %+v", c)
	}
	if got := c.Spec.Cmd; got[len(got)-2] != "--requirepass" || got[len(got)-1] != "secret" {
		t.Errorf("cmd = %v", got)
	}
	// The port on the Mac is published explicitly, and kept on later passes,
	// so a restarted container keeps it.
	if c.Spec.Ports[0].HostPort != status.HostPort {
		t.Errorf("published %d, status %d", c.Spec.Ports[0].HostPort, status.HostPort)
	}
	st.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, Status: status})
	o, _ = st.Get(o.Kind, o.ID)
	created := c.Created
	if out, err = r.Reconcile(ctx, o); err != nil || out.Status.(model.DBStatus).HostPort != status.HostPort || docker.Containers["t-cache-cache"].Created != created {
		t.Errorf("second pass: %+v, %v, recreated: %v", out, err, docker.Containers["t-cache-cache"].Created != created)
	}

	// A stopped environment stops the container and keeps everything else.
	st.SetTags(o.Kind, o.ID, map[string]string{"env": "dev"})
	environments.Set(st, "dev", true)
	o, _ = st.Get(o.Kind, o.ID)
	if out, err := r.Reconcile(ctx, o); err != nil || out.Phase != store.PhaseStopped {
		t.Fatalf("stopped: %+v, %v", out, err)
	}
	if c := docker.Containers["t-cache-cache"]; c == nil || c.Running {
		t.Errorf("container after stop: %+v", c)
	}
	environments.Set(st, "dev", false)
	if out, err := r.Reconcile(ctx, o); err != nil || out.Phase != "" || !docker.Containers["t-cache-cache"].Running {
		t.Errorf("started: %+v, %v", out, err)
	}

	if err := r.Finalize(ctx, o); err != nil {
		t.Fatal(err)
	}
	if _, ok := docker.Containers["t-cache-cache"]; ok {
		t.Error("container left after finalize")
	}
}

func TestEngineVersions(t *testing.T) {
	for _, v := range []string{"14", "16.4", "17"} {
		if e, err := Postgres(v, "u", "p", "", 5432, 0); err != nil || e.Image != "postgres:"+v[:2]+"-alpine" {
			t.Errorf("postgres %s: %v, %v", v, e.Image, err)
		}
	}
	if _, err := Postgres("12", "u", "p", "", 5432, 0); err == nil {
		t.Error("postgres 12 accepted")
	}
	if e, _ := Valkey("redis", "7.1", "", 6379, 0, ""); e.Image != "valkey/valkey:7.2-alpine" {
		t.Errorf("redis 7.1 runs on %s", e.Image)
	}
	if _, err := Valkey("redis", "5.0.6", "", 6379, 0, ""); err == nil {
		t.Error("redis 5 accepted")
	}
	if _, err := Valkey("valkey", "8.0", "", 6379, 0, "allkeys-lur"); err == nil {
		t.Error("unknown eviction policy accepted")
	}
	if _, err := MongoDB("5.0.0", "u", "p", 27017, 0); err != nil {
		t.Error(err)
	}
}

// A password changed by ModifyDBCluster is set in the database, which
// still holds an older one.
func TestPasswordChange(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	ctx := context.Background()
	docker := runtime.NewFakeDocker()
	st.Create(model.KindVPC, "vpc-1", "", model.VPCSpec{}, nil)
	st.UpdateStatus(model.KindVPC, "vpc-1", store.StatusUpdate{Phase: store.PhaseActive})
	docker.EnsureNetwork(ctx, "t-vpc-1", nil)
	o, _ := st.Create(model.KindDBCluster, "horde", "", model.DBClusterSpec{}, nil)

	held := "first-password" // what the database holds
	var changes int
	docker.ExecFunc = func(_ string, cmd []string) (int, string) {
		if cmd[0] != "mongosh" || cmd[len(cmd)-2] != "--eval" || !strings.Contains(cmd[len(cmd)-1], "changeUserPassword") {
			return 0, "1" // the readiness check
		}
		if old := cmd[slices.Index(cmd, "-p")+1]; old != held {
			return 1, "MongoServerError: Authentication failed."
		}
		changes++
		held = cmd[len(cmd)-1][strings.LastIndex(cmd[len(cmd)-1], `, "`)+3 : len(cmd[len(cmd)-1])-2]
		return 0, ""
	}
	password, history := "first-password", []string(nil)
	r := &Reconciler{Instance: "t", Store: st, Docker: docker, Desired: func(*store.Object) (Desired, error) {
		e, err := MongoDB("5.0.0", "horde", password, 27017, 0)
		return Desired{VPCID: "vpc-1", Service: "docdb", Engine: e, Password: password, PasswordHistory: history}, err
	}}
	reconcileOnce := func() model.DBStatus {
		t.Helper()
		out, err := r.Reconcile(ctx, o)
		if err != nil || out.Phase != "" {
			t.Fatalf("reconcile: %+v, %v", out, err)
		}
		st.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive, Status: out.Status})
		o, _ = st.Get(o.Kind, o.ID)
		return out.Status.(model.DBStatus)
	}

	first := reconcileOnce()
	if first.PasswordHash != passwordHash("first-password") {
		t.Errorf("hash = %q", first.PasswordHash)
	}
	reconcileOnce()
	if changes != 1 {
		t.Errorf("set %d times for one password", changes)
	}
	// Two changes before the database was reached: it holds the oldest.
	password, history = "third-password", []string{"first-password", "second-password"}
	if s := reconcileOnce(); held != "third-password" || s.PasswordHash != passwordHash("third-password") {
		t.Errorf("database holds %q, hash %q", held, s.PasswordHash)
	}
}
