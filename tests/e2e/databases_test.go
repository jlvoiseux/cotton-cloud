//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"testing"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
)

type dbEndpoint struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
}

// Milestone 7: Postgres, Valkey and MongoDB on the VPC's network, reached
// from a pod at their AWS endpoints and from the Mac at their published
// ports.
func TestDatabases(t *testing.T) {
	h := start(t)
	dir := h.copyStack("tests/e2e/testdata/databases")
	h.tofu(dir, "init")
	h.tofu(dir, "apply", "-auto-approve")
	h.requireNoChanges(dir)

	var pg, cache, docdb dbEndpoint
	for name, v := range map[string]*dbEndpoint{"postgres": &pg, "cache": &cache, "docdb": &docdb} {
		if err := json.Unmarshal([]byte(h.tofu(dir, "output", "-json", name)), v); err != nil || v.Address == "" {
			t.Fatalf("output %s: %+v, %v", name, v, err)
		}
	}
	if pg.Address != model.DBAddress("e2e-postgres", "rds") || pg.Port != 5432 || cache.Port != 6379 || docdb.Port != 27017 {
		t.Errorf("endpoints: %+v %+v %+v", pg, cache, docdb)
	}

	// From a pod in the same VPC, at the endpoints AWS reports.
	ctx := context.Background()
	kube, err := h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "e2e"))
	if err != nil {
		t.Fatal(err)
	}
	var checks []string
	for _, e := range []dbEndpoint{pg, cache, docdb} {
		checks = append(checks, fmt.Sprintf("nc -z -w 5 %s %d", e.Address, e.Port))
	}
	_, err = kube.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "db-check"},
		Spec: corev1.PodSpec{RestartPolicy: corev1.RestartPolicyNever, Containers: []corev1.Container{{
			Name: "check", Image: "busybox:1.37", Command: []string{"sh", "-c", strings.Join(checks, " && ")},
		}}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	var phase corev1.PodPhase
	h.waitFor("pod reaches every database", 2*time.Minute, func() bool {
		p, err := kube.CoreV1().Pods("default").Get(ctx, "db-check", metav1.GetOptions{})
		if err == nil {
			phase = p.Status.Phase
		}
		return phase == corev1.PodSucceeded || phase == corev1.PodFailed
	})
	if phase != corev1.PodSucceeded {
		t.Errorf("pod could not reach the databases: %s", phase)
	}

	// From the Mac, at the published ports.
	eps := h.app.Endpoints().Databases
	if got := valkeyPing(t, eps[model.KindCacheReplicationGroup+"/e2e-cache"].Host); got != "+PONG" {
		t.Errorf("valkey PING from the Mac = %q", got)
	}
	if got := postgresSSLProbe(t, eps[model.KindDBInstance+"/e2e-postgres"].Host); got != 'N' {
		t.Errorf("postgres SSLRequest from the Mac = %q", got)
	}

	h.tofu(dir, "destroy", "-auto-approve")
	h.waitFor("everything gone", 2*time.Minute, func() bool {
		return len(h.managedObjects(model.KindDBInstance, model.KindDBCluster, model.KindCacheReplicationGroup,
			model.KindDBSubnetGroup, model.KindCacheSubnetGroup, model.KindVPC)) == 0
	})
}

func valkeyPing(t *testing.T, addr string) string {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	conn.Write([]byte("PING\r\n"))
	line, _ := bufio.NewReader(conn).ReadString('\n')
	return strings.TrimSpace(line)
}

// postgresSSLProbe sends an SSLRequest; a Postgres server answers with a
// single byte, 'S' or 'N'.
func postgresSSLProbe(t *testing.T, addr string) byte {
	t.Helper()
	conn, err := net.DialTimeout("tcp", addr, 5*time.Second)
	if err != nil {
		t.Fatalf("dial %s: %v", addr, err)
	}
	defer conn.Close()
	conn.SetDeadline(time.Now().Add(5 * time.Second))
	conn.Write([]byte{0, 0, 0, 8, 0x04, 0xd2, 0x16, 0x2f})
	b := make([]byte, 1)
	if _, err := conn.Read(b); err != nil {
		t.Fatalf("read from %s: %v", addr, err)
	}
	return b[0]
}
