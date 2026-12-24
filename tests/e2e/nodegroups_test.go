//go:build e2e

package e2e

import (
	"bytes"
	"context"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkeks "github.com/aws/aws-sdk-go-v2/service/eks"
	ekstypes "github.com/aws/aws-sdk-go-v2/service/eks/types"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
)

// Node groups as k3d agents, scaling by hand and by the cluster
// autoscaler, a UDP port on a game node reached from the Mac, the storage
// classes, pod identity, and a shell in a container through Headlamp.
func TestNodegroups(t *testing.T) {
	h := startWith(t, func(c *app.Config) { c.VolumesDir = filepath.Join(c.DataDir, "volumes") })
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

	h.requirePodIdentity(ctx, kube)
	h.requireS3FromPods(ctx, kube)
	h.requireIsolation(ctx, kube, h.tofu(dir, "output", "-raw", "other_vpc_id"))
	h.requireStorage(ctx, kube)
	if out := h.execThroughHeadlamp(ctx, "e2e", "udp-echo", []string{"echo", "through-headlamp"}); out != "through-headlamp\n" {
		t.Errorf("exec through Headlamp = %q", out)
	}

	// Scale up the way the agent-scaler does:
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

	h.requireAutoscaling(ctx, kube)
	h.requireNodes(ctx, kube, model.K3dServerName(instance, "e2e"), game0)

	h.tofu(dir, "destroy", "-auto-approve")
	h.waitFor("everything gone", 120*time.Second, func() bool {
		return len(h.managedObjects(model.KindEKSNodegroup, model.KindEKSCluster, model.KindVPC)) == 0
	})
	// The gp3-retain volume holds data: it outlives its cluster.
	if err := exec.Command("docker", "volume", "inspect", model.ClusterRetainVolume(instance, "e2e")).Run(); err != nil {
		t.Errorf("gp3-retain volume with data removed with its cluster: %v", err)
	}
}

// requireNodes checks what Cotton Cloud sets on node containers: the
// control plane's memory cap, the image age limit, the API server's name on
// the VPC, and the Mac's address, which must survive a restart by Docker.
func (h *harness) requireNodes(ctx context.Context, kube kubernetes.Interface, server, agent string) {
	h.t.Helper()
	run := func(args ...string) string {
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			h.t.Errorf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	if mem := strings.TrimSpace(run("inspect", "-f", "{{.HostConfig.Memory}}", server)); mem != "2147483648" {
		h.t.Errorf("control plane capped at %s bytes", mem)
	}
	for _, n := range []string{server, agent} {
		cfg, err := kube.CoreV1().RESTClient().Get().AbsPath("/api/v1/nodes/" + n + "/proxy/configz").DoRaw(ctx)
		if err != nil || !strings.Contains(string(cfg), `"imageMaximumGCAge":"24h0m0s"`) {
			h.t.Errorf("%s keeps unused images: %v", n, err)
		}
	}
	run("exec", agent, "nslookup", model.ClusterHostname("e2e"))
	for _, n := range []string{agent, server} {
		run("restart", n)
		run("exec", n, "grep", "host.k3d.internal", "/etc/hosts")
	}
	h.waitFor("API server after its restart", 2*time.Minute, func() bool {
		_, err := kube.CoreV1().Nodes().Get(ctx, agent, metav1.GetOptions{})
		return err == nil
	})
}

// requirePodIdentity runs the AWS CLI in a pod of the associated service
// account: it gets the role's credentials from the agent and calls Cotton
// Cloud with them.
func (h *harness) requirePodIdentity(ctx context.Context, kube kubernetes.Interface) {
	h.t.Helper()
	ok, out := h.runPod(ctx, kube, "whoami", corev1.PodSpec{
		ServiceAccountName: "pod-identity",
		Containers: []corev1.Container{{Name: "aws", Image: "amazon/aws-cli:2.27.50",
			Args: []string{"sts", "get-caller-identity", "--query", "Arn", "--output", "text"}}},
	})
	if !ok || !strings.Contains(out, ":assumed-role/e2e-pod/") {
		h.t.Errorf("pod identity: succeeded %v, caller %q", ok, out)
	}
}

// requireS3FromPods uploads and reads back with the AWS CLI in a pod, at the
// S3 address pod identity gives it, addressing the bucket by path and by
// host name, in one request and in parts.
func (h *harness) requireS3FromPods(ctx context.Context, kube kubernetes.Interface) {
	h.t.Helper()
	ok, out := h.runPod(ctx, kube, "s3", corev1.PodSpec{
		ServiceAccountName: "pod-identity",
		Containers: []corev1.Container{{Name: "aws", Image: "amazon/aws-cli:2.27.50", Command: []string{"bash", "-exc", `
test "$AWS_ENDPOINT_URL_S3" = http://s3.cotton.internal:8333
head -c 20000000 /dev/urandom > /tmp/big; echo hello > /tmp/small
aws s3 mb s3://e2e-pods
for style in path virtual; do
  aws configure set default.s3.addressing_style $style
  for f in small big; do
    aws s3 cp --no-progress /tmp/$f s3://e2e-pods/$style/$f
    aws s3 cp --no-progress s3://e2e-pods/$style/$f /tmp/back
    cmp /tmp/$f /tmp/back
  done
done
test $(aws s3 ls --recursive s3://e2e-pods | wc -l) = 4
aws s3 rb --force s3://e2e-pods
`}}},
	})
	if !ok {
		h.t.Errorf("S3 from a pod:\n%s", out)
	}
}

// requireIsolation finds that neither pods nor a node's own processes reach
// a container of another VPC by its address, while its neighbours do.
func (h *harness) requireIsolation(ctx context.Context, kube kubernetes.Interface, vpcID string) {
	h.t.Helper()
	network := model.VPCNetworkName(instance, vpcID)
	name := instance + "-isolation"
	run := func(args ...string) string {
		h.t.Helper()
		out, err := exec.Command("docker", args...).CombinedOutput()
		if err != nil {
			h.t.Fatalf("docker %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("run", "-d", "--rm", "--name", name, "--network", network, "busybox:1.37", "httpd", "-f", "-p", "80")
	defer run("rm", "-f", name)
	ip := run("inspect", "-f", `{{(index .NetworkSettings.Networks "`+network+`").IPAddress}}`, name)
	probe := "nc -z -w 3 " + ip + " 80"
	run("run", "--rm", "--network", network, "busybox:1.37", "sh", "-c", probe)
	for pod, hostNetwork := range map[string]bool{"isolation-pod": false, "isolation-host": true} {
		if ok, _ := h.runPod(ctx, kube, pod, corev1.PodSpec{HostNetwork: hostNetwork, Containers: []corev1.Container{shell(probe)}}); ok {
			h.t.Errorf("%s reaches %s in another VPC", pod, ip)
		}
	}
}

// requireStorage writes to a gp3-retain and an st1 volume, deletes the
// claims, and finds the data: the gp3-retain volume's in the cluster's
// Docker volume, the st1 volume's in the Mac folder.
func (h *harness) requireStorage(ctx context.Context, kube kubernetes.Interface) {
	h.t.Helper()
	claims := kube.CoreV1().PersistentVolumeClaims("default")
	for name, class := range map[string]string{"retained": model.StorageClassGP3Retain, "on-mac": model.StorageClassST1} {
		class := class
		if _, err := claims.Create(ctx, &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: corev1.PersistentVolumeClaimSpec{
				StorageClassName: &class,
				AccessModes:      []corev1.PersistentVolumeAccessMode{corev1.ReadWriteOnce},
				Resources:        corev1.VolumeResourceRequirements{Requests: corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")}},
			},
		}, metav1.CreateOptions{}); err != nil {
			h.t.Fatal(err)
		}
	}
	writer := shell("echo kept > /retained/kept && echo mac > /on-mac/mac")
	writer.VolumeMounts = []corev1.VolumeMount{{Name: "retained", MountPath: "/retained"}, {Name: "on-mac", MountPath: "/on-mac"}}
	vol := func(claim string) corev1.Volume {
		return corev1.Volume{Name: claim, VolumeSource: corev1.VolumeSource{PersistentVolumeClaim: &corev1.PersistentVolumeClaimVolumeSource{ClaimName: claim}}}
	}
	if ok, out := h.runPod(ctx, kube, "writer", corev1.PodSpec{Containers: []corev1.Container{writer},
		Volumes: []corev1.Volume{vol("retained"), vol("on-mac")}}); !ok {
		h.t.Fatalf("writer pod failed: %s", out)
	}
	pvc, err := claims.Get(ctx, "retained", metav1.GetOptions{})
	if err != nil {
		h.t.Fatal(err)
	}
	pvName := pvc.Spec.VolumeName

	kube.CoreV1().Pods("default").Delete(ctx, "writer", metav1.DeleteOptions{})
	for _, name := range []string{"retained", "on-mac"} {
		if err := claims.Delete(ctx, name, metav1.DeleteOptions{}); err != nil {
			h.t.Fatal(err)
		}
	}
	h.waitFor("gp3-retain volume released, not deleted", 2*time.Minute, func() bool {
		pv, err := kube.CoreV1().PersistentVolumes().Get(ctx, pvName, metav1.GetOptions{})
		return err == nil && pv.Status.Phase == corev1.VolumeReleased
	})
	node := model.K3dNodeName(instance, "e2e", "system", 0)
	out, err := exec.Command("docker", "exec", node, "sh", "-c", "cat "+model.NodePathGP3Retain+"/*/kept").CombinedOutput()
	if err != nil || strings.TrimSpace(string(out)) != "kept" {
		h.t.Errorf("gp3-retain data after the claim was deleted: %q, %v", out, err)
	}
	files, _ := filepath.Glob(filepath.Join(model.ST1Dir(h.cfg.VolumesDir, instance, "e2e"), "*", "mac"))
	if len(files) != 1 {
		h.t.Fatalf("st1 data on the Mac: %v", files)
	}
	if b, err := os.ReadFile(files[0]); err != nil || strings.TrimSpace(string(b)) != "mac" {
		h.t.Errorf("st1 file on the Mac = %q, %v", b, err)
	}
}

// execThroughHeadlamp runs cmd in a pod with Kubernetes' exec over a
// WebSocket, as Headlamp's terminal does, through the Headlamp proxy on
// the Mac rather than the cluster's API. Headlamp may not know the cluster
// yet (it reloads its kubeconfig every few seconds): it retries.
func (h *harness) execThroughHeadlamp(ctx context.Context, cluster, pod string, cmd []string) string {
	h.t.Helper()
	if h.app.HeadlampProxy == nil {
		h.t.Fatal("Headlamp is off")
	}
	cfg := &rest.Config{Host: "http://" + h.app.HeadlampProxy.Addr() + "/clusters/" + cluster}
	kube, err := kubernetes.NewForConfig(cfg)
	if err != nil {
		h.t.Fatal(err)
	}
	u := kube.CoreV1().RESTClient().Post().Namespace("default").Resource("pods").Name(pod).SubResource("exec").
		VersionedParams(&corev1.PodExecOptions{Command: cmd, Stdout: true, Stderr: true}, scheme.ParameterCodec).URL()
	var out, stderr bytes.Buffer
	var last error
	h.waitFor("exec through Headlamp", 2*time.Minute, func() bool {
		ex, err := remotecommand.NewWebSocketExecutor(cfg, "GET", u.String())
		if err != nil {
			h.t.Fatal(err)
		}
		out.Reset()
		stderr.Reset()
		last = ex.StreamWithContext(ctx, remotecommand.StreamOptions{Stdout: &out, Stderr: &stderr})
		return last == nil
	})
	return out.String()
}

// requireAutoscaling makes a pod that only the empty build group can take:
// the cluster autoscaler adds the node, then removes it once the pod is
// gone.
func (h *harness) requireAutoscaling(ctx context.Context, kube kubernetes.Interface) {
	h.t.Helper()
	build0 := model.K3dNodeName(instance, "e2e", "build", 0)
	c := shell("sleep 3600")
	c.Resources.Requests = corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("100m")}
	pods := kube.CoreV1().Pods("default")
	if _, err := pods.Create(ctx, &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "needs-build"},
		Spec: corev1.PodSpec{
			NodeSelector: map[string]string{"role": "build"},
			Tolerations:  []corev1.Toleration{{Key: "dedicated", Operator: corev1.TolerationOpEqual, Value: "build", Effect: corev1.TaintEffectNoSchedule}},
			Containers:   []corev1.Container{c},
		},
	}, metav1.CreateOptions{}); err != nil {
		h.t.Fatal(err)
	}
	h.waitFor("the autoscaler to add a build node and the pod to run on it", 6*time.Minute, func() bool {
		p, err := pods.Get(ctx, "needs-build", metav1.GetOptions{})
		return err == nil && p.Status.Phase == corev1.PodRunning && p.Spec.NodeName == build0
	})
	zero := int64(0)
	if err := pods.Delete(ctx, "needs-build", metav1.DeleteOptions{GracePeriodSeconds: &zero}); err != nil {
		h.t.Fatal(err)
	}
	h.waitFor("the autoscaler to remove the idle build node", 8*time.Minute, func() bool {
		_, err := kube.CoreV1().Nodes().Get(ctx, build0, metav1.GetOptions{})
		return err != nil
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
