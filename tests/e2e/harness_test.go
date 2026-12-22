//go:build e2e

// Package e2e runs OpenTofu against a real Cotton Cloud instance on Docker.
// Run with: go test -tags e2e ./tests/e2e/ (needs Docker and tofu).
package e2e

import (
	"cmp"
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
)

// Instance is the name of the test instance; it is purged before and after.
// Different tests can run side by side, each run with its own name, of which
// none starts with another, and its own E2E_API_PORT, 60 apart.
var instance = cmp.Or(os.Getenv("E2E_INSTANCE"), "cottone2e")

func init() {
	if p, err := strconv.Atoi(os.Getenv("E2E_API_PORT")); err == nil {
		model.APIPortFirst, model.APIPortLast = p, p+59
	}
}

type harness struct {
	t   *testing.T
	app *app.App
	cfg app.Config
	env []string

	stop func() // stops the running app
}

// start runs a fresh instance in-process and waits for its regional
// services.
func start(t *testing.T) *harness {
	t.Helper()
	return startWith(t, nil)
}

// startWith starts Cotton Cloud with a changed configuration. The
// observability stack is off unless a test turns it on: it costs every
// test four containers.
func startWith(t *testing.T, configure func(*app.Config)) *harness {
	t.Helper()
	if _, err := exec.LookPath("tofu"); err != nil {
		t.Skip("tofu not in PATH")
	}
	cfg := app.Config{
		Instance:  instance,
		Listen:    listenAddr(),
		DataDir:   t.TempDir(),
		Region:    "us-east-1",
		AccountID: "123456789012",
		LogLevel:  "info",
		S3Port:    0,
		// A free port, so a developer instance on 4568 is left alone. Not 0:
		// Docker Desktop publishes a random port under another number inside
		// its VM, where docker push runs.
		RegistryPort: freePort(t),
		GrafanaPort:  0,
		ServerMemory: "2g", // the default of cotton serve
	}
	if configure != nil {
		configure(&cfg)
	}
	if err := app.Reset(context.Background(), cfg, true); err != nil {
		t.Fatalf("reset before: %v", err)
	}
	h := &harness{t: t, cfg: cfg}
	t.Cleanup(func() {
		h.stop()
		if os.Getenv("E2E_KEEP") == "" {
			if err := app.Reset(context.Background(), cfg, true); err != nil {
				t.Errorf("reset after: %v", err)
			}
		}
	})
	h.run()
	h.env = append(os.Environ(),
		"AWS_ENDPOINT_URL=http://localhost:"+port(h.app.Server.Addr()),
		"AWS_ENDPOINT_URL_S3=http://localhost:"+port(h.app.S3Proxy.Addr()),
		"AWS_REGION=us-east-1",
		"AWS_ACCESS_KEY_ID=cotton",
		"AWS_SECRET_ACCESS_KEY=cotton",
		"AWS_EC2_METADATA_DISABLED=true",
		"TF_IN_AUTOMATION=1",
		"TF_PLUGIN_CACHE_DIR="+pluginCache(t),
	)
	return h
}

// run starts the app on the harness's configuration and waits for its
// regional services.
func (h *harness) run() {
	h.t.Helper()
	a, err := app.New(h.cfg)
	if err != nil {
		h.t.Fatalf("app: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- a.Run(ctx) }()
	h.app = a
	h.stop = func() {
		cancel()
		if err := <-done; err != nil {
			h.t.Logf("app stopped: %v", err)
		}
		h.stop = func() {}
	}
	h.waitFor("regional services", 3*time.Minute, func() bool {
		for _, name := range a.Regional.Names() {
			if _, ok := regional.Endpoint(a.Store, name); !ok {
				return false
			}
		}
		return a.Server.Addr() != "" && a.S3Proxy.Addr() != ""
	})
	// A restart keeps the ports: clusters call the API's webhook on the
	// port they were created with, and tofu keeps its endpoints.
	h.cfg.Listen = a.Server.Addr()
	h.cfg.S3Port, _ = strconv.Atoi(port(a.S3Proxy.Addr()))
}

// restart stops Cotton Cloud and starts it again on the same data dir and
// ports, as a developer restarting the process would. Containers, clusters
// and volumes keep running in between.
func (h *harness) restart() {
	h.t.Helper()
	h.stop()
	h.run()
}

func listenAddr() string {
	if v := os.Getenv("E2E_LISTEN"); v != "" {
		return v // on Linux, e.g. 0.0.0.0:<port>, so containers reach the host
	}
	return "127.0.0.1:0"
}

func pluginCache(t *testing.T) string {
	dir := filepath.Join(os.TempDir(), instance+"-plugin-cache") // not safe to share between runs
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	return dir
}

func port(addr string) string { return addr[strings.LastIndex(addr, ":")+1:] }

func (h *harness) waitFor(what string, timeout time.Duration, cond func() bool) {
	h.t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(time.Second)
	}
	h.t.Fatalf("timed out after %s waiting for %s", timeout, what)
}

// repoRoot is the repository root, relative to this package.
const repoRoot = "../.."

// copyStack copies platform/ and the stack at rel (relative to the
// repository root) into a temp dir with the same layout, so module sources
// resolve and .terraform and local state never land in the source tree.
// It returns the stack's directory in the copy.
func (h *harness) copyStack(rel string) string {
	h.t.Helper()
	root := h.t.TempDir()
	for _, dir := range []string{"platform", rel} {
		h.copyTree(filepath.Join(repoRoot, dir), filepath.Join(root, dir))
	}
	return filepath.Join(root, rel)
}

func (h *harness) copyTree(src, dst string) {
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		name := info.Name()
		if name == ".terraform" || strings.HasSuffix(name, ".tfstate") || strings.HasSuffix(name, ".tfstate.backup") || name == ".terraform.lock.hcl" {
			if info.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		rel, _ := filepath.Rel(src, path)
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		return os.WriteFile(target, b, 0o644)
	})
	if err != nil {
		h.t.Fatalf("copy %s: %v", src, err)
	}
}

// tofu runs tofu in dir and fails the test on error.
func (h *harness) tofu(dir string, args ...string) string {
	h.t.Helper()
	out, err := h.tofuErr(dir, args...)
	if err != nil {
		h.t.Fatalf("tofu %s failed: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func (h *harness) tofuErr(dir string, args ...string) (string, error) {
	h.t.Helper()
	args = append(args, "-no-color")
	h.t.Logf("tofu %s (in %s)", strings.Join(args, " "), filepath.Base(dir))
	cmd := exec.Command("tofu", args...)
	cmd.Dir = dir
	cmd.Env = h.env
	start := time.Now()
	out, err := cmd.CombinedOutput()
	h.t.Logf("  took %s", time.Since(start).Round(time.Second))
	if os.Getenv("E2E_TOFU_OUTPUT") != "" {
		h.t.Log(string(out))
	}
	return string(out), err
}

// requireNoChanges re-plans and fails if anything would change.
func (h *harness) requireNoChanges(dir string, args ...string) {
	h.t.Helper()
	out, err := h.tofuErr(dir, append([]string{"plan", "-detailed-exitcode"}, args...)...)
	if err != nil {
		h.t.Fatalf("re-plan not clean (%v):\n%s", err, out)
	}
}

// managedObjects lists the objects of the given kinds still in the store.
func (h *harness) managedObjects(kinds ...string) []string {
	var left []string
	for _, k := range kinds {
		objs, _ := h.app.Store.List(k)
		for _, o := range objs {
			left = append(left, fmt.Sprintf("%s/%s", o.Kind, o.ID))
		}
	}
	return left
}

func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	return l.Addr().(*net.TCPAddr).Port
}
