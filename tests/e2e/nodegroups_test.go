//go:build e2e

package e2e

import (
	"context"
	"net"
	"testing"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
)

// Node groups as k3d agents, scaling, and a UDP port on a game
// node reached from the Mac.
func TestNodegroups(t *testing.T) {
	h := start(t)
	dir := h.copyStack("tests/e2e/testdata/nodegroups")
	h.tofu(dir, "init")
	h.tofu(dir, "apply", "-auto-approve")
	h.requireNoChanges(dir)

	ctx := context.Background()
	kube, err := h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "e2e"))
	if err != nil {
		t.Fatal(err)
	}
	game0 := model.K3dNodeName(instance, "e2e", "game", 0)
	game1 := model.K3dNodeName(instance, "e2e", "game", 1)
	node, err := kube.CoreV1().Nodes().Get(ctx, game0, metav1.GetOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if node.Labels[model.KubeLabelNodegroup] != "game" || node.Labels["role"] != "game" || len(node.Spec.Taints) != 1 {
		t.Errorf("game node labels %v, taints %v", node.Labels, node.Spec.Taints)
	}
	if _, err := kube.CoreV1().Nodes().Get(ctx, model.K3dNodeName(instance, "e2e", "system", 0), metav1.GetOptions{}); err != nil {
		t.Errorf("system node: %v", err)
	}

	// The echo pod's host port 7005 on node 0 is 17005 on the Mac.
	if got := udpEcho(t, "127.0.0.1:17005", "ping"); got != "ping" {
		t.Errorf("UDP echo = %q", got)
	}

	// Scale up the way the cluster autoscaler and the agent-scaler do:
	// the module ignores desired_size, so Tofu does not. Node 1
	// publishes the range at 17010.
	eksc := sdkeks.NewFromConfig(sdkclient.Config("us-east-1", "http://localhost:"+port(h.app.Server.Addr())))
	resize := func(n int32) {
		t.Helper()
		if _, err := eksc.UpdateNodegroupConfig(ctx, &sdkeks.UpdateNodegroupConfigInput{ClusterName: sdkaws.String("e2e"),
			NodegroupName: sdkaws.String("game"), ScalingConfig: &ekstypes.NodegroupScalingConfig{DesiredSize: sdkaws.Int32(n)}}); err != nil {
			t.Fatalf("resize to %d: %v", n, err)
		}
	}
	resize(2)
	h.waitFor("node 1 joined", 3*time.Minute, func() bool {
		node, err = kube.CoreV1().Nodes().Get(ctx, game1, metav1.GetOptions{})
		return err == nil
	})
	h.requireNoChanges(dir)
	if node.Labels[model.KubeLabelHostPortOffset] != "10010" {
		t.Errorf("node 1 offset label = %q", node.Labels[model.KubeLabelHostPortOffset])
	}

	// Scale down: node 1 and its Node object go.
	resize(1)
	h.waitFor("node 1 removed", 3*time.Minute, func() bool {
		_, err := kube.CoreV1().Nodes().Get(ctx, game1, metav1.GetOptions{})
		return err != nil
	})
	nodes, _ := h.app.Clusters.Nodes(ctx, model.K3dClusterName(instance, "e2e"), nil)
	if len(nodes) != 2 {
		t.Errorf("agents after scale down: %+v", nodes)
	}

	h.tofu(dir, "destroy", "-auto-approve")
	h.waitFor("everything gone", 120*time.Second, func() bool {
		return len(h.managedObjects(model.KindEKSNodegroup, model.KindEKSCluster, model.KindVPC)) == 0
	})
}

func udpEcho(t *testing.T, addr, msg string) string {
	t.Helper()
	conn, err := net.Dial("udp", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	buf := make([]byte, 64)
	// UDP is lossy and the forward may take a moment to appear: retry.
	for i := 0; i < 10; i++ {
		conn.Write([]byte(msg))
		conn.SetReadDeadline(time.Now().Add(time.Second))
		if n, err := conn.Read(buf); err == nil {
			return string(buf[:n])
		}
	}
	return ""
}
