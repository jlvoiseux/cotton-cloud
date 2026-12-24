//go:build e2e

package e2e

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkec2 "github.com/aws/aws-sdk-go-v2/service/ec2"
	sdkrds "github.com/aws/aws-sdk-go-v2/service/rds"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
)

type dbEndpoint struct {
	Address string `json:"address"`
	Port    int    `json:"port"`
}

// Postgres, Valkey and MongoDB on the VPC's network, reached
// from a pod at their AWS endpoints and from the Mac at their published
// ports; Postgres seeded from a fixture, then restored from a snapshot.
func TestDatabases(t *testing.T) {
	h := start(t)
	if err := os.WriteFile(filepath.Join(h.app.Config.SeedDir, "fixture.sql"),
		[]byte("CREATE TABLE fixture (v text);\nINSERT INTO fixture VALUES ('seeded');\n"), 0o600); err != nil {
		t.Fatal(err)
	}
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

	// Each database has a group of its own, open to the cluster's.
	ec2c := sdkec2.NewFromConfig(sdkclient.Config("us-east-1", "http://localhost:"+port(h.app.Server.Addr())))
	groups, err := ec2c.DescribeSecurityGroups(context.Background(), &sdkec2.DescribeSecurityGroupsInput{})
	if err != nil {
		t.Fatal(err)
	}
	opened := map[string]string{}
	for _, g := range groups.SecurityGroups {
		for _, p := range g.IpPermissions {
			if p.FromPort != nil && len(p.UserIdGroupPairs) == 1 {
				opened[*g.GroupName] = fmt.Sprintf("%d from %s", *p.FromPort, *p.UserIdGroupPairs[0].GroupId)
			}
		}
	}
	var eksSpec model.EKSClusterSpec
	if o, err := h.app.Store.Get(model.KindEKSCluster, "e2e"); err != nil {
		t.Fatal(err)
	} else {
		o.DecodeSpec(&eksSpec)
	}
	for name, port := range map[string]int{"e2e-postgres": 5432, "e2e-cache": 6379, "e2e-docdb": 27017} {
		if want := fmt.Sprintf("%d from %s", port, eksSpec.ClusterSecurityGroupID); opened[name] != want {
			t.Errorf("group %s admits %q, want %q", name, opened[name], want)
		}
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

	// The fixture was loaded; a snapshot of the database restores it into
	// a new one, as dev starts from a prod snapshot.
	h.waitFor("Postgres seeded from the fixture", 2*time.Minute, func() bool {
		return h.psql("e2e-postgres", "SELECT v FROM fixture") == "seeded"
	})
	rdsc := sdkrds.NewFromConfig(sdkclient.Config("us-east-1", "http://localhost:"+port(h.app.Server.Addr())))
	if _, err := rdsc.CreateDBSnapshot(ctx, &sdkrds.CreateDBSnapshotInput{
		DBInstanceIdentifier: sdkaws.String("e2e-postgres"), DBSnapshotIdentifier: sdkaws.String("e2e-seeded")}); err != nil {
		t.Fatal(err)
	}
	h.waitFor("snapshot available", 2*time.Minute, func() bool {
		out, err := rdsc.DescribeDBSnapshots(ctx, &sdkrds.DescribeDBSnapshotsInput{DBSnapshotIdentifier: sdkaws.String("e2e-seeded")})
		return err == nil && len(out.DBSnapshots) == 1 && sdkaws.ToString(out.DBSnapshots[0].Status) == "available"
	})
	restore := []string{"-var", "restore_from=e2e-seeded"}
	h.tofu(dir, append([]string{"apply", "-auto-approve"}, restore...)...)
	h.requireNoChanges(dir, restore...)
	h.waitFor("restored Postgres has the snapshot's data", 2*time.Minute, func() bool {
		return h.psql("e2e-restored-postgres", "SELECT v FROM fixture") == "seeded"
	})

	h.tofu(dir, append([]string{"destroy", "-auto-approve"}, restore...)...)
	if _, err := rdsc.DeleteDBSnapshot(ctx, &sdkrds.DeleteDBSnapshotInput{DBSnapshotIdentifier: sdkaws.String("e2e-seeded")}); err != nil {
		t.Errorf("delete snapshot: %v", err)
	}
	h.waitFor("everything gone", 2*time.Minute, func() bool {
		return len(h.managedObjects(model.KindDBInstance, model.KindDBCluster, model.KindCacheReplicationGroup,
			model.KindDBSubnetGroup, model.KindCacheSubnetGroup, model.KindSecurityGroup, model.KindVPC)) == 0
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

// psql runs a query in an RDS instance's container, as the module's
// master user, and returns its unaligned output ("" on error).
func (h *harness) psql(id, query string) string {
	out, err := exec.Command("docker", "exec", model.DBContainerName(instance, "rds", id),
		"psql", "-U", "app", "-d", "game", "-tAc", query).Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
