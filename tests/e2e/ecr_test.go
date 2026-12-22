//go:build e2e

package e2e

import (
	"context"
	"os/exec"
	"strings"
	"testing"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdkecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
)

const sourceImage = "busybox:1.37"

// Push an image from the Mac to an ECR repository created by
// Tofu, and run it in a cluster, which pulls it through its mirror.
func TestECR(t *testing.T) {
	h := start(t)
	dir := h.copyStack("tests/e2e/testdata/ecr")
	h.tofu(dir, "init")
	h.tofu(dir, "apply", "-auto-approve")
	h.requireNoChanges(dir)
	repo := strings.TrimSpace(h.tofu(dir, "output", "-raw", "repository_url"))
	if !strings.HasPrefix(repo, "127.0.0.1:") || !strings.HasSuffix(repo, "/e2e/echo") {
		t.Fatalf("repository_url = %q", repo)
	}

	image := repo + ":v1"
	docker(t, "pull", sourceImage)
	docker(t, "tag", sourceImage, image)
	docker(t, "push", image)
	t.Cleanup(func() { exec.Command("docker", "rmi", image).Run() })

	// Its tags are immutable: another image over v1 is refused.
	docker(t, "pull", "busybox:1.36")
	docker(t, "tag", "busybox:1.36", image)
	if out, err := exec.Command("docker", "push", image).CombinedOutput(); err == nil || !strings.Contains(string(out), "repository is immutable") {
		t.Errorf("push over v1: %v\n%s", err, out)
	}
	docker(t, "tag", "busybox:1.36", repo+":v2")
	docker(t, "push", repo+":v2")
	docker(t, "rmi", repo+":v2")

	ctx := context.Background()
	kube, err := h.app.Clusters.Kube(ctx, model.K3dClusterName(instance, "e2e"))
	if err != nil {
		t.Fatal(err)
	}
	_, err = kube.CoreV1().Pods("default").Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "from-ecr"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "main", Image: image, Command: []string{"sleep", "3600"},
		}}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	h.waitFor("pod running from the ECR image", 2*time.Minute, func() bool {
		p, err := kube.CoreV1().Pods("default").Get(ctx, "from-ecr", metav1.GetOptions{})
		return err == nil && p.Status.Phase == corev1.PodRunning
	})

	client := sdkecr.NewFromConfig(sdkaws.Config{
		Region:       "us-east-1",
		Credentials:  credentials.NewStaticCredentialsProvider("cotton", "cotton", ""),
		BaseEndpoint: sdkaws.String("http://localhost:" + port(h.app.Server.Addr())),
	})
	imgs, err := client.DescribeImages(ctx, &sdkecr.DescribeImagesInput{RepositoryName: sdkaws.String("e2e/echo")})
	if err != nil || len(imgs.ImageDetails) != 2 {
		t.Errorf("DescribeImages = %+v, %v", imgs, err)
	}

	h.tofu(dir, "destroy", "-auto-approve")
	if objs := h.managedObjects(model.KindECRRepository); len(objs) != 0 {
		t.Errorf("repositories left: %v", objs)
	}
}

func docker(t *testing.T, args ...string) {
	t.Helper()
	if out, err := exec.Command("docker", args...).CombinedOutput(); err != nil {
		t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
	}
}
