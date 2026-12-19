//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/jlvoiseux/cotton_cloud/internal/app"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/regional"
)

const gameServerImage = "us-docker.pkg.dev/agones-images/examples/simple-game-server:0.39"

// Milestone 9, acceptance: the City of Stars platform stack. The bootstrap,
// the shared stack, dev and prod apply from platform/ with remote state on
// Cotton Cloud's S3; Agones runs a game server that answers over UDP from
// the Mac; Cotton Cloud restarts without losing anything; destroying every
// stack leaves nothing behind.
func TestPlatform(t *testing.T) {
	h := startWith(t, func(c *app.Config) { c.Observability = true })
	backend := "-backend-config=use_path_style=true"

	boot := h.copyStack("platform/bootstrap")
	h.tofu(boot, "init")
	h.tofu(boot, "apply", "-auto-approve", "-var", "s3_use_path_style=true")

	envs := []string{"shared", "dev", "prod"}
	dirs := map[string]string{}
	for _, env := range envs {
		dirs[env] = h.copyStack("platform/envs/" + env)
		h.tofu(dirs[env], "init", backend)
		h.tofu(dirs[env], "apply", "-auto-approve")
		h.requireNoChanges(dirs[env])
	}

	ctx := context.Background()
	kube, err := h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "dev"))
	if err != nil {
		t.Fatal(err)
	}
	addr := h.gameServer(ctx, kube, "smoke")
	if got := udpEcho(t, addr, "hello\n"); !strings.HasPrefix(got, "ACK") {
		t.Fatalf("game server at %s answered %q", addr, got)
	}

	// Restart: the state, clusters, databases and game server are all still
	// there, and no stack wants changes.
	before := h.phases()
	h.restart()
	h.waitFor("every object back to its phase", 3*time.Minute, func() bool {
		after := h.phases()
		if len(after) != len(before) {
			return false
		}
		for k, phase := range before {
			if after[k] != phase {
				return false
			}
		}
		return true
	})
	for _, env := range envs {
		h.requireNoChanges(dirs[env])
	}
	if got := udpEcho(t, addr, "again\n"); !strings.HasPrefix(got, "ACK") {
		t.Errorf("after restart, game server answered %q", got)
	}

	for i := len(envs) - 1; i >= 0; i-- {
		h.tofu(dirs[envs[i]], "destroy", "-auto-approve")
	}
	h.tofu(boot, "destroy", "-auto-approve", "-var", "s3_use_path_style=true", "-var", "force_destroy=true")
	h.requireNothingLeft()
}

// phases maps every object in the store to its phase. Records, which no
// reconciler handles, stay pending.
func (h *harness) phases() map[string]string {
	objs, err := h.app.Store.ListAll()
	if err != nil {
		h.t.Fatal(err)
	}
	m := map[string]string{}
	for _, o := range objs {
		m[o.Kind+"/"+o.ID] = o.Phase
	}
	return m
}

// gameServer starts an Agones game server on the gameservers node group and
// returns its address on the Mac once it is Ready.
func (h *harness) gameServer(ctx context.Context, kube kubernetes.Interface, name string) string {
	h.t.Helper()
	gs := map[string]any{
		"apiVersion": "agones.dev/v1",
		"kind":       "GameServer",
		"metadata":   map[string]any{"name": name, "namespace": "default"},
		"spec": map[string]any{
			"ports": []any{map[string]any{"name": "default", "portPolicy": "Dynamic", "containerPort": 7654, "protocol": "UDP"}},
			"template": map[string]any{"spec": map[string]any{
				"nodeSelector": map[string]any{"role": "gameservers"},
				"tolerations":  []any{map[string]any{"key": "dedicated", "operator": "Equal", "value": "gameservers", "effect": "NoSchedule"}},
				"containers": []any{map[string]any{
					"name": "simple-game-server", "image": gameServerImage,
					"resources": map[string]any{"requests": map[string]any{"cpu": "20m", "memory": "32Mi"}},
				}},
			}},
		},
	}
	body, _ := json.Marshal(gs)
	rest := kube.Discovery().RESTClient()
	path := "/apis/agones.dev/v1/namespaces/default/gameservers"
	if err := rest.Post().AbsPath(path).SetHeader("Content-Type", "application/json").Body(body).Do(ctx).Error(); err != nil {
		h.t.Fatalf("create game server: %v", err)
	}
	var status struct {
		Status struct {
			State    string `json:"state"`
			NodeName string `json:"nodeName"`
			Ports    []struct {
				Port int `json:"port"`
			} `json:"ports"`
		} `json:"status"`
	}
	h.waitFor("game server Ready", 5*time.Minute, func() bool {
		b, err := rest.Get().AbsPath(path, name).DoRaw(ctx)
		return err == nil && json.Unmarshal(b, &status) == nil && status.Status.State == "Ready"
	})
	node, err := kube.CoreV1().Nodes().Get(ctx, status.Status.NodeName, metav1.GetOptions{})
	if err != nil {
		h.t.Fatal(err)
	}
	offset, err := strconv.Atoi(node.Labels[model.KubeLabelHostPortOffset])
	if err != nil || len(status.Status.Ports) == 0 {
		h.t.Fatalf("node %s offset %q, ports %+v", node.Name, node.Labels[model.KubeLabelHostPortOffset], status.Status.Ports)
	}
	return fmt.Sprintf("127.0.0.1:%d", status.Status.Ports[0].Port+offset)
}

// requireNothingLeft fails if the store holds anything but the regional
// services, or Docker holds a container, volume or network of the instance
// that is not theirs.
func (h *harness) requireNothingLeft() {
	h.t.Helper()
	// Deletes finish after the API answers: give the reconcilers a moment.
	var left []string
	deadline := time.Now().Add(2 * time.Minute)
	for {
		left = h.leftovers()
		if len(left) == 0 || time.Now().After(deadline) {
			break
		}
		time.Sleep(2 * time.Second)
	}
	for _, l := range left {
		h.t.Errorf("left: %s", l)
	}
}

func (h *harness) leftovers() []string {
	var left []string
	objs, _ := h.app.Store.ListAll()
	for _, o := range objs {
		if o.Kind != regional.Kind {
			left = append(left, fmt.Sprintf("store %s/%s (%s)", o.Kind, o.ID, o.Phase))
		}
	}
	regionalNames := map[string]bool{h.app.Regional.NetworkName(): true}
	for _, name := range h.app.Regional.Names() {
		regionalNames[h.app.Regional.ContainerName(name)] = true
		regionalNames[instance+"-"+name+"-data"] = true
	}
	for _, what := range [][]string{
		{"ps", "-a", "--format", "{{.Names}}"},
		{"volume", "ls", "--format", "{{.Name}}"},
		{"network", "ls", "--format", "{{.Name}}"},
	} {
		out, err := exec.Command("docker", what...).Output()
		if err != nil {
			h.t.Fatalf("docker %s: %v", what[0], err)
		}
		for _, name := range strings.Fields(string(out)) {
			if strings.Contains(name, instance) && !regionalNames[name] {
				left = append(left, "docker "+what[0]+" "+name)
			}
		}
	}
	return left
}
