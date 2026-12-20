//go:build e2e

package e2e

import (
	"context"
	"strings"
	"time"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// runPod runs a pod to completion in the default namespace and returns
// whether it succeeded, and its logs.
func (h *harness) runPod(ctx context.Context, kube kubernetes.Interface, name string, spec corev1.PodSpec) (bool, string) {
	h.t.Helper()
	spec.RestartPolicy = corev1.RestartPolicyNever
	pods := kube.CoreV1().Pods("default")
	if _, err := pods.Create(ctx, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: name}, Spec: spec}, metav1.CreateOptions{}); err != nil {
		h.t.Fatalf("pod %s: %v", name, err)
	}
	var phase corev1.PodPhase
	h.waitFor("pod "+name+" to finish", 4*time.Minute, func() bool {
		if p, err := pods.Get(ctx, name, metav1.GetOptions{}); err == nil {
			phase = p.Status.Phase
		}
		return phase == corev1.PodSucceeded || phase == corev1.PodFailed
	})
	logs, _ := pods.GetLogs(name, &corev1.PodLogOptions{}).DoRaw(ctx)
	return phase == corev1.PodSucceeded, strings.TrimSpace(string(logs))
}

// shell is a busybox container running script.
func shell(script string) corev1.Container {
	return corev1.Container{Name: "sh", Image: "busybox:1.37", Command: []string{"sh", "-c", script}}
}
