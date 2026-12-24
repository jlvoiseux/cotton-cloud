package environments

import (
	"context"

	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
)

// WorkloadsReady reports whether every Deployment, StatefulSet and
// DaemonSet of a cluster has the replicas it asks for, updated and ready.
func WorkloadsReady(ctx context.Context, kube kubernetes.Interface) (bool, error) {
	apps := kube.AppsV1()
	deployments, err := apps.Deployments("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	for _, d := range deployments.Items {
		want := replicas(d.Spec.Replicas)
		if d.Status.ObservedGeneration < d.Generation || d.Status.UpdatedReplicas < want || d.Status.AvailableReplicas < want {
			return false, nil
		}
	}
	sets, err := apps.StatefulSets("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	for _, s := range sets.Items {
		if s.Status.ObservedGeneration < s.Generation || s.Status.ReadyReplicas < replicas(s.Spec.Replicas) {
			return false, nil
		}
	}
	daemons, err := apps.DaemonSets("").List(ctx, metav1.ListOptions{})
	if err != nil {
		return false, err
	}
	for _, d := range daemons.Items {
		if d.Status.ObservedGeneration < d.Generation || d.Status.NumberReady < d.Status.DesiredNumberScheduled {
			return false, nil
		}
	}
	return true, nil
}

func replicas(n *int32) int32 {
	if n == nil {
		return 1
	}
	return *n
}
