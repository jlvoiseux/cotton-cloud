//go:build e2e

package e2e

import (
	"context"
	"testing"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
)

// Milestone 4: an EKS cluster on its VPC's network, reached by the
// Kubernetes provider with an EKS token through the webhook.
func TestEKSCluster(t *testing.T) {
	h := start(t)
	dir := h.copyStack("tests/e2e/testdata/cluster")
	h.tofu(dir, "init")
	h.tofu(dir, "apply", "-auto-approve")
	h.requireNoChanges(dir)

	ctx := context.Background()
	k3dName := model.K3dClusterName(instance, "e2e")
	kube, err := h.app.Clusters.Kube(ctx, k3dName)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := kube.CoreV1().Namespaces().Get(ctx, "smoke", metav1.GetOptions{}); err != nil {
		t.Errorf("namespace created by Tofu not found: %v", err)
	}
	nodes, err := kube.CoreV1().Nodes().List(ctx, metav1.ListOptions{})
	if err != nil || len(nodes.Items) != 1 || len(nodes.Items[0].Spec.Taints) == 0 {
		t.Errorf("want one tainted control-plane node, got %+v (%v)", nodes, err)
	}

	h.tofu(dir, "destroy", "-auto-approve")
	h.waitFor("cluster and VPC gone", 120e9, func() bool {
		return len(h.managedObjects(model.KindEKSCluster, model.KindVPC)) == 0
	})
	if info, _ := h.app.Clusters.Get(ctx, k3dName); info != nil {
		t.Errorf("k3d cluster %s still exists", k3dName)
	}
}
