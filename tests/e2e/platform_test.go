//go:build e2e

package e2e

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os/exec"
	"strconv"
	"strings"
	"testing"
	"time"

	sdkrds "github.com/aws/aws-sdk-go-v2/service/rds"
	mdns "github.com/miekg/dns"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
)

const gameServerImage = "us-docker.pkg.dev/agones-images/examples/simple-game-server:0.39"

// The City of Stars platform stack. The bootstrap,
// the shared stack, tools, dev and prod apply from platform/ with remote state on
// Cotton Cloud's S3; Agones runs a game server that answers over UDP from
// the Mac; Cotton Cloud restarts without losing anything; destroying every
// stack leaves nothing behind.
func TestPlatform(t *testing.T) {
	h := startWith(t, func(c *app.Config) { c.Observability = true })
	backend := "-backend-config=use_path_style=true"

	boot := h.copyStack("platform/bootstrap")
	h.tofu(boot, "init")
	h.tofu(boot, "apply", "-auto-approve", "-var", "s3_use_path_style=true")

	envs := []string{"shared", "tools", "dev", "prod"}
	dirs := map[string]string{}
	for _, env := range envs {
		dirs[env] = h.copyStack("platform/envs/" + env)
		h.tofu(dirs[env], "init", backend)
		h.tofu(dirs[env], "apply", "-auto-approve")
		h.requireNoChanges(dirs[env])
	}

	h.requireIngresses(map[string]int{"tools": 8100, "dev": 8200, "prod": 8300})

	ctx := context.Background()
	h.requirePeering(ctx, dirs)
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
	h.deleteFinalSnapshots()
	h.requireNothingLeft()
}

// deleteFinalSnapshots deletes the snapshots the databases left when
// destroyed (skip_final_snapshot = false), as one would on AWS: they
// outlive their database on purpose.
func (h *harness) deleteFinalSnapshots() {
	h.t.Helper()
	ctx := context.Background()
	c := sdkrds.NewFromConfig(sdkclient.Config("us-east-1", "http://localhost:"+port(h.app.Server.Addr())))
	snaps, err := c.DescribeDBSnapshots(ctx, &sdkrds.DescribeDBSnapshotsInput{})
	if err != nil {
		h.t.Fatal(err)
	}
	for _, s := range snaps.DBSnapshots {
		if _, err := c.DeleteDBSnapshot(ctx, &sdkrds.DeleteDBSnapshotInput{DBSnapshotIdentifier: s.DBSnapshotIdentifier}); err != nil {
			h.t.Errorf("delete snapshot %s: %v", *s.DBSnapshotIdentifier, err)
		}
	}
	csnaps, err := c.DescribeDBClusterSnapshots(ctx, &sdkrds.DescribeDBClusterSnapshotsInput{})
	if err != nil {
		h.t.Fatal(err)
	}
	for _, s := range csnaps.DBClusterSnapshots {
		if _, err := c.DeleteDBClusterSnapshot(ctx, &sdkrds.DeleteDBClusterSnapshotInput{DBClusterSnapshotIdentifier: s.DBClusterSnapshotIdentifier}); err != nil {
			h.t.Errorf("delete cluster snapshot %s: %v", *s.DBClusterSnapshotIdentifier, err)
		}
	}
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
		// An environment's record outlives its resources, on purpose: the
		// API no longer lists it.
		if o.Kind != regional.Kind && o.Kind != model.KindEnvironment {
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

// requireIngresses checks each environment's names and ingress from the
// Mac: *.<env>.cottoncloud.internal answers 127.0.0.1 on Cotton Cloud's DNS, and
// Traefik answers on the env's port (404: no route yet).
func (h *harness) requireIngresses(ports map[string]int) {
	h.t.Helper()
	for env, p := range ports {
		q := new(mdns.Msg)
		q.SetQuestion("api."+env+".cottoncloud.internal.", mdns.TypeA)
		m, err := mdns.Exchange(q, h.app.DNS.Addr)
		if err != nil || len(m.Answer) != 1 || m.Answer[0].(*mdns.A).A.String() != "127.0.0.1" {
			h.t.Errorf("api.%s.cottoncloud.internal: %v %v", env, m, err)
		}
		url := fmt.Sprintf("http://127.0.0.1:%d/", p)
		h.waitFor(env+" ingress on "+url, 2*time.Minute, func() bool {
			req, _ := http.NewRequest("GET", url, nil)
			req.Host = "api." + env + ".cottoncloud.internal"
			resp, err := http.DefaultClient.Do(req)
			if err != nil {
				return false
			}
			resp.Body.Close()
			return resp.StatusCode == http.StatusNotFound && strings.Contains(resp.Header.Get("Content-Type"), "text/plain")
		})
	}
}

// requirePeering checks dev's one-way peering from tools: a tools pod
// reaches dev's Postgres, a dev pod does not reach tools' DocumentDB.
func (h *harness) requirePeering(ctx context.Context, dirs map[string]string) {
	h.t.Helper()
	var devPG, toolsDocDB dbEndpoint
	for v, src := range map[*dbEndpoint][2]string{&devPG: {"dev", "postgres"}, &toolsDocDB: {"tools", "docdb"}} {
		if err := json.Unmarshal([]byte(h.tofu(dirs[src[0]], "output", "-json", src[1])), v); err != nil || v.Address == "" {
			h.t.Fatalf("output %s of %s: %+v, %v", src[1], src[0], v, err)
		}
	}
	probe := func(env string, to dbEndpoint) bool {
		kube, err := h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, env))
		if err != nil {
			h.t.Fatal(err)
		}
		ok, _ := h.runPod(ctx, kube, "peering-probe", corev1.PodSpec{Containers: []corev1.Container{
			shell(fmt.Sprintf("nc -z -w 5 %s %d", to.Address, to.Port))}})
		return ok
	}
	if !probe("tools", devPG) {
		h.t.Errorf("tools cannot reach dev's Postgres at %s:%d through the peering", devPG.Address, devPG.Port)
	}
	if probe("dev", toolsDocDB) {
		h.t.Errorf("dev reaches tools' DocumentDB at %s:%d: the peering is one-way", toolsDocDB.Address, toolsDocDB.Port)
	}
	// Whatever the VPC IDs drawn, a peered node keeps its own VPC's default
	// route, or its published ports stop answering.
	node := model.K3dNodeName(instance, "tools", "system", 0)
	const own = `(index .NetworkSettings.Networks (index .Config.Labels "k3d.cluster.network"))`
	out, err := exec.Command("docker", "inspect", "-f", "{{"+own+".Gateway}}{{range .NetworkSettings.Networks}} {{.GwPriority}}{{end}}", node).Output()
	gateway, priorities, _ := strings.Cut(strings.TrimSpace(string(out)), " ")
	route, rerr := exec.Command("docker", "exec", node, "ip", "route", "show", "default").Output()
	if err != nil || rerr != nil || gateway == "" || !strings.Contains(string(route), "via "+gateway+" ") || !strings.Contains(priorities, "-1") {
		h.t.Errorf("%s: gateway %q, priorities %q, default route %q, %v %v", node, gateway, priorities, route, err, rerr)
	}
}
