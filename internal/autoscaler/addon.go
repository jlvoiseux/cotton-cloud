package autoscaler

import (
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// Image is the upstream cluster autoscaler, matching the clusters' minor
// version.
const Image = "registry.k8s.io/autoscaling/cluster-autoscaler:v1.34.1"

const (
	namespace = "kube-system"
	name      = "cotton-cluster-autoscaler"
)

// Args are lean settings for a farm on one Mac: quick scale-down so idle
// nodes give their memory back.
var Args = []string{
	"--cloud-provider=externalgrpc",
	"--cloud-config=/config/cloud-config",
	"--scan-interval=10s",
	"--expander=least-waste",
	"--scale-down-unneeded-time=2m",
	"--scale-down-delay-after-add=2m",
	"--scale-down-unready-time=5m",
	"--unremovable-node-recheck-timeout=1m",
	"--max-node-provision-time=5m",
	"--skip-nodes-with-local-storage=false",
	"--skip-nodes-with-system-pods=false",
	"--leader-elect=false",
	"--v=2",
}

func typeMeta(apiVersion, kind string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: apiVersion, Kind: kind}
}

// Objects are the autoscaler's Kubernetes objects, in apply order. It
// reaches its provider at host:port (host.k3d.internal and the cluster's
// listener).
func Objects(host string, port int) []any {
	labels := map[string]string{"app.kubernetes.io/name": name, "app.kubernetes.io/managed-by": "cotton-cloud"}
	meta := metav1.ObjectMeta{Name: name, Namespace: namespace, Labels: labels}
	clusterMeta := metav1.ObjectMeta{Name: name, Labels: labels}
	read := []string{"get", "list", "watch"}
	one := int32(1)
	config := fmt.Sprintf("address: %s:%d\ngrpc_timeout: 10s\n", host, port)
	return []any{
		&corev1.ServiceAccount{TypeMeta: typeMeta("v1", "ServiceAccount"), ObjectMeta: meta},
		&rbacv1.ClusterRole{TypeMeta: typeMeta("rbac.authorization.k8s.io/v1", "ClusterRole"), ObjectMeta: clusterMeta,
			Rules: []rbacv1.PolicyRule{
				// It simulates scheduling, so it reads nearly everything.
				{APIGroups: []string{"*"}, Resources: []string{"*"}, Verbs: read},
				{APIGroups: []string{""}, Resources: []string{"nodes"}, Verbs: []string{"update", "patch", "delete"}},
				{APIGroups: []string{""}, Resources: []string{"pods/eviction"}, Verbs: []string{"create"}},
				{APIGroups: []string{""}, Resources: []string{"pods/status"}, Verbs: []string{"update"}},
				{APIGroups: []string{""}, Resources: []string{"events"}, Verbs: []string{"create", "patch"}},
				{APIGroups: []string{"events.k8s.io"}, Resources: []string{"events"}, Verbs: []string{"create", "patch"}},
				{APIGroups: []string{""}, Resources: []string{"configmaps"}, Verbs: []string{"create", "update", "patch", "delete"}},
				{APIGroups: []string{"coordination.k8s.io"}, Resources: []string{"leases"}, Verbs: []string{"create", "update", "patch"}},
			}},
		&rbacv1.ClusterRoleBinding{TypeMeta: typeMeta("rbac.authorization.k8s.io/v1", "ClusterRoleBinding"), ObjectMeta: clusterMeta,
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: name},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: name, Namespace: namespace}}},
		&corev1.ConfigMap{TypeMeta: typeMeta("v1", "ConfigMap"), ObjectMeta: meta, Data: map[string]string{"cloud-config": config}},
		&appsv1.Deployment{TypeMeta: typeMeta("apps/v1", "Deployment"), ObjectMeta: meta, Spec: appsv1.DeploymentSpec{
			Replicas: &one,
			Selector: &metav1.LabelSelector{MatchLabels: labels},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: labels, Annotations: map[string]string{
					// A new port rolls the pod.
					"cotton.cloud/provider": fmt.Sprintf("%s:%d", host, port),
					"prometheus.io/scrape":  "true", "prometheus.io/port": "8085"}},
				Spec: corev1.PodSpec{
					ServiceAccountName: name,
					PriorityClassName:  "system-cluster-critical",
					// On the server node: never on a node it could remove.
					NodeSelector: map[string]string{"node-role.kubernetes.io/control-plane": "true"},
					Tolerations: []corev1.Toleration{
						{Key: "node-role.kubernetes.io/control-plane", Operator: corev1.TolerationOpExists, Effect: corev1.TaintEffectNoSchedule},
						{Key: "CriticalAddonsOnly", Operator: corev1.TolerationOpExists},
					},
					Containers: []corev1.Container{{
						Name:    "cluster-autoscaler",
						Image:   Image,
						Command: append([]string{"./cluster-autoscaler"}, Args...),
						Ports:   []corev1.ContainerPort{{Name: "metrics", ContainerPort: 8085}},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("20m"), corev1.ResourceMemory: resource.MustParse("96Mi")},
							Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("256Mi")},
						},
						VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/config", ReadOnly: true}},
					}},
					Volumes: []corev1.Volume{{Name: "config", VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: name}}}}},
				},
			},
		}},
	}
}
