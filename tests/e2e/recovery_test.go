//go:build e2e

package e2e

import (
	"context"
	"net"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/server"
)

// Recovery: Cotton Cloud killed in the middle of an apply, a
// node container deleted, a database container stopped, and every
// container of the instance stopped at once (what restarting Docker does).
// Each time the platform comes back on its own and Tofu sees no drift.
func TestRecovery(t *testing.T) {
	// Nodes as an older Cotton Cloud made them, upgraded further down.
	setup := runtime.NodeSetup
	runtime.NodeSetup = "older"
	t.Cleanup(func() { runtime.NodeSetup = setup })
	h := start(t)
	ctx := context.Background()
	dir := h.copyStack("tests/e2e/testdata/recovery")
	h.tofu(dir, "init")

	// Kill Cotton Cloud while the cluster is being created, start it again,
	// and let the same apply finish. If tofu gave up meanwhile, a second
	// apply must converge.
	apply := exec.Command("tofu", "apply", "-auto-approve", "-no-color")
	apply.Dir, apply.Env = dir, h.env
	var out strings.Builder
	apply.Stdout, apply.Stderr = &out, &out
	if err := apply.Start(); err != nil {
		t.Fatal(err)
	}
	h.waitFor("cluster creation under way", 5*time.Minute, func() bool {
		_, err := h.app.Store.Get(model.KindEKSCluster, "e2e")
		return err == nil
	})
	h.stop()
	time.Sleep(5 * time.Second)
	h.run()
	if err := apply.Wait(); err != nil {
		t.Logf("apply interrupted by the restart (%v), applying again:\n%s", err, out.String())
		h.tofu(dir, "apply", "-auto-approve")
	}
	h.requireNoChanges(dir)

	kube, err := h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "e2e"))
	if err != nil {
		t.Fatal(err)
	}
	readyNodes := func(want int) func() bool {
		return func() bool {
			nodes, err := kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
			if err != nil {
				return false
			}
			ready := 0
			for _, n := range nodes.Items {
				for _, c := range n.Status.Conditions {
					if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
						ready++
					}
				}
			}
			return ready == want
		}
	}
	// Server, system node, game node.
	h.waitFor("three ready nodes", 3*time.Minute, readyNodes(3))

	// A newer Cotton Cloud replaces the nodes; the cluster keeps its state.
	if _, err := kube.CoreV1().ConfigMaps("default").Create(ctx, &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Name: "kept"}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	h.stop()
	runtime.NodeSetup = setup
	h.run()
	h.waitFor("every node upgraded", 5*time.Minute, func() bool {
		out, err := exec.Command("docker", "ps", "-q", "--filter", "name="+instance+"-e2e", "--filter", "label=cotton.cloud/node-setup="+setup).Output()
		return err == nil && len(strings.Fields(string(out))) == 3
	})
	h.waitFor("cluster API after the upgrade", 3*time.Minute, func() bool {
		if kube, err = h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "e2e")); err != nil {
			return false
		}
		_, err = kube.CoreV1().ConfigMaps("default").Get(ctx, "kept", metav1.GetOptions{})
		return err == nil
	})
	h.waitFor("nodes ready after the upgrade", 5*time.Minute, readyNodes(3))
	if out, err := exec.Command("docker", "ps", "-aq", "--filter", "name="+instance+"-e2e-server-0-old").Output(); err != nil || len(out) != 0 {
		t.Errorf("old server container left: %s %v", out, err)
	}
	h.requireNoChanges(dir)

	// A node deleted behind Cotton Cloud's back is recreated.
	// Agents are named by Cotton Cloud, without k3d's prefix.
	node := model.K3dNodeName(instance, "e2e", "game", 0)
	docker(t, "rm", "-f", node)
	if exec.Command("docker", "inspect", node).Run() == nil {
		t.Fatalf("node %s still exists after docker rm", node)
	}
	deleted := time.Now()
	h.waitFor("deleted node registered again", 4*time.Minute, func() bool {
		n, err := kube.CoreV1().Nodes().Get(ctx, node, metav1.GetOptions{})
		if err != nil || n.CreationTimestamp.Time.Before(deleted.Add(-time.Second)) {
			return false
		}
		for _, c := range n.Status.Conditions {
			if c.Type == corev1.NodeReady && c.Status == corev1.ConditionTrue {
				return true
			}
		}
		return false
	})

	// A stopped database is started again.
	db := h.postgresAddr()
	docker(t, "stop", model.DBContainerName(instance, "rds", "e2e-postgres"))
	h.waitFor("database answering again", 3*time.Minute, func() bool { return postgresAnswers(db) })
	if again := h.postgresAddr(); again != db {
		t.Errorf("database moved from %s to %s", db, again)
	}

	// Every container stopped, as by a Docker restart.
	ids, err := exec.Command("docker", "ps", "-q", "--filter", "name="+instance).Output()
	if err != nil {
		t.Fatal(err)
	}
	docker(t, append([]string{"stop"}, strings.Fields(string(ids))...)...)
	h.waitFor("database answering after the stop", 5*time.Minute, func() bool { return postgresAnswers(db) })
	h.waitFor("cluster API back", 5*time.Minute, func() bool {
		kube, err = h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "e2e"))
		return err == nil
	})
	h.waitFor("nodes ready after the stop", 5*time.Minute, readyNodes(3))
	h.requireNoChanges(dir)
	h.requireSystemPods(ctx, kube)

	// The environment stopped and started again, as cotton stop does.
	h.setEnvironment("recovery", "stop")
	h.waitFor("environment containers stopped", 3*time.Minute, func() bool {
		out, err := exec.Command("docker", "ps", "-q", "--filter", "name="+instance+"-e2e").Output()
		return err == nil && len(strings.TrimSpace(string(out))) == 0 && !postgresAnswers(db)
	})
	h.requireNoChanges(dir)
	h.setEnvironment("recovery", "start")
	h.waitFor("database answering after start", 5*time.Minute, func() bool { return postgresAnswers(db) })
	h.waitFor("cluster API back after start", 5*time.Minute, func() bool {
		kube, err = h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "e2e"))
		return err == nil
	})
	h.waitFor("nodes ready after start", 5*time.Minute, readyNodes(3))
	h.requireNoChanges(dir)

	h.tofu(dir, "destroy", "-auto-approve")
	h.requireNothingLeft()
}

// setEnvironment stops or starts an environment through the API.
func (h *harness) setEnvironment(env, action string) {
	h.t.Helper()
	req, _ := http.NewRequest(http.MethodPost, "http://"+h.cfg.Listen+"/_cotton/environments/"+env+"/"+action, nil)
	token, err := server.ReadToken(h.cfg.DataDir)
	if err != nil {
		h.t.Fatal(err)
	}
	req.Header.Set(server.TokenHeader, token)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		h.t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		h.t.Fatalf("%s %s: %s", action, env, resp.Status)
	}
}

// postgresAddr is the Postgres instance's address on the Mac.
func (h *harness) postgresAddr() string {
	h.t.Helper()
	objs, _ := h.app.Store.List(model.KindDBInstance)
	if len(objs) != 1 {
		h.t.Fatalf("db instances: %d", len(objs))
	}
	var s model.DBStatus
	objs[0].DecodeStatus(&s)
	return net.JoinHostPort("127.0.0.1", strconv.Itoa(s.HostPort))
}

// postgresAnswers is true when a Postgres server answers an SSLRequest.
func postgresAnswers(addr string) bool {
	conn, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(2 * time.Second))
	conn.Write([]byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f})
	b := make([]byte, 1)
	_, err = conn.Read(b)
	return err == nil && (b[0] == 'S' || b[0] == 'N')
}

// requireSystemPods waits for CoreDNS to run again.
func (h *harness) requireSystemPods(ctx context.Context, kube kubernetes.Interface) {
	h.t.Helper()
	h.waitFor("CoreDNS running", 3*time.Minute, func() bool {
		pods, err := kube.CoreV1().Pods("kube-system").List(ctx, metav1.ListOptions{LabelSelector: "k8s-app=kube-dns"})
		if err != nil || len(pods.Items) == 0 {
			return false
		}
		for _, p := range pods.Items {
			if p.Status.Phase != corev1.PodRunning {
				return false
			}
		}
		return true
	})
}
