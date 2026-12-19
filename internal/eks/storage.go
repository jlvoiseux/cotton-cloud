package eks

import (
	"encoding/json"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
)

// The aws-ebs-csi-driver add-on: rancher's local-path-provisioner, in its
// shared file system mode, under the EBS driver's name. Every node mounts
// the cluster's storage at the same paths (model.NodeVolumes), so volumes
// have no node affinity: a pod rescheduled to another node, after its node
// was deleted or its group scaled to zero, finds its data.
const (
	EBSProvisioner         = "ebs.csi.aws.com"
	ImageLocalPath         = "rancher/local-path-provisioner:v0.0.31"
	ImageHelper            = "busybox:1.37"
	ebsNamespace           = "kube-system"
	ebsName                = "ebs-csi-controller"
	ebsConfigMap           = "ebs-csi-config"
	ebsServiceAccount      = "ebs-csi-controller-sa"
	defaultClassAnnotation = "storageclass.kubernetes.io/is-default-class"
)

// storageClasses maps each class to its path in the nodes and its reclaim
// policy.
var storageClasses = []struct {
	Name, Path string
	Reclaim    corev1.PersistentVolumeReclaimPolicy
}{
	{model.StorageClassGP3, model.NodePathGP3, corev1.PersistentVolumeReclaimDelete},
	{model.StorageClassGP3Retain, model.NodePathGP3Retain, corev1.PersistentVolumeReclaimRetain},
	{model.StorageClassST1, model.NodePathST1, corev1.PersistentVolumeReclaimRetain},
}

const helperPod = `apiVersion: v1
kind: Pod
metadata:
  name: helper-pod
spec:
  priorityClassName: system-node-critical
  tolerations:
    - operator: Exists
  containers:
    - name: helper-pod
      image: ` + ImageHelper + `
      imagePullPolicy: IfNotPresent
`

func ebsObjects() []any {
	labels := map[string]string{"app.kubernetes.io/name": "aws-ebs-csi-driver", "app.kubernetes.io/managed-by": "cotton-cloud"}
	meta := func(name string) metav1.ObjectMeta {
		return metav1.ObjectMeta{Name: name, Namespace: ebsNamespace, Labels: labels}
	}
	clusterMeta := func(name string) metav1.ObjectMeta { return metav1.ObjectMeta{Name: name, Labels: labels} }
	configs := map[string]map[string]string{}
	for _, c := range storageClasses {
		configs[c.Name] = map[string]string{"sharedFileSystemPath": c.Path}
	}
	cfg, _ := json.MarshalIndent(map[string]any{"nodePathMap": []any{}, "storageClassConfigs": configs}, "", "  ")
	objs := []any{
		&corev1.ServiceAccount{TypeMeta: typeMeta("v1", "ServiceAccount"), ObjectMeta: meta(ebsServiceAccount)},
		&rbacv1.ClusterRole{TypeMeta: typeMeta("rbac.authorization.k8s.io/v1", "ClusterRole"), ObjectMeta: clusterMeta("cotton-ebs-csi"),
			Rules: []rbacv1.PolicyRule{
				{APIGroups: []string{""}, Resources: []string{"nodes", "persistentvolumeclaims", "configmaps", "pods", "pods/log"}, Verbs: []string{"get", "list", "watch"}},
				{APIGroups: []string{""}, Resources: []string{"persistentvolumes"}, Verbs: []string{"get", "list", "watch", "create", "patch", "update", "delete"}},
				{APIGroups: []string{""}, Resources: []string{"events"}, Verbs: []string{"create", "patch"}},
				{APIGroups: []string{"storage.k8s.io"}, Resources: []string{"storageclasses"}, Verbs: []string{"get", "list", "watch"}},
			}},
		&rbacv1.ClusterRoleBinding{TypeMeta: typeMeta("rbac.authorization.k8s.io/v1", "ClusterRoleBinding"), ObjectMeta: clusterMeta("cotton-ebs-csi"),
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "ClusterRole", Name: "cotton-ebs-csi"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: ebsServiceAccount, Namespace: ebsNamespace}}},
		&rbacv1.Role{TypeMeta: typeMeta("rbac.authorization.k8s.io/v1", "Role"), ObjectMeta: meta("cotton-ebs-csi"),
			Rules: []rbacv1.PolicyRule{{APIGroups: []string{""}, Resources: []string{"pods"}, Verbs: []string{"get", "list", "watch", "create", "patch", "update", "delete"}}}},
		&rbacv1.RoleBinding{TypeMeta: typeMeta("rbac.authorization.k8s.io/v1", "RoleBinding"), ObjectMeta: meta("cotton-ebs-csi"),
			RoleRef:  rbacv1.RoleRef{APIGroup: "rbac.authorization.k8s.io", Kind: "Role", Name: "cotton-ebs-csi"},
			Subjects: []rbacv1.Subject{{Kind: "ServiceAccount", Name: ebsServiceAccount, Namespace: ebsNamespace}}},
		&corev1.ConfigMap{TypeMeta: typeMeta("v1", "ConfigMap"), ObjectMeta: meta(ebsConfigMap), Data: map[string]string{
			"config.json":    string(cfg),
			"setup":          "#!/bin/sh\nset -eu\nmkdir -m 0777 -p \"$VOL_DIR\"\n",
			"teardown":       "#!/bin/sh\nset -eu\nrm -rf \"$VOL_DIR\"\n",
			"helperPod.yaml": helperPod,
		}},
		&appsv1.Deployment{TypeMeta: typeMeta("apps/v1", "Deployment"), ObjectMeta: meta(ebsName), Spec: appsv1.DeploymentSpec{
			Replicas: ptr(int32(1)),
			Selector: &metav1.LabelSelector{MatchLabels: map[string]string{"app": ebsName}},
			Template: corev1.PodTemplateSpec{
				ObjectMeta: metav1.ObjectMeta{Labels: map[string]string{"app": ebsName}},
				Spec: corev1.PodSpec{
					ServiceAccountName: ebsServiceAccount,
					PriorityClassName:  "system-cluster-critical",
					Tolerations:        tolerateAll,
					Containers: []corev1.Container{{
						Name:  "provisioner",
						Image: ImageLocalPath,
						Command: []string{"local-path-provisioner", "start", "--config", "/etc/config/config.json",
							"--provisioner-name", EBSProvisioner, "--namespace", ebsNamespace,
							"--configmap-name", ebsConfigMap, "--service-account-name", ebsServiceAccount,
							"--helper-image", ImageHelper},
						Env: []corev1.EnvVar{
							{Name: "POD_NAMESPACE", Value: ebsNamespace},
							{Name: "CONFIG_MOUNT_PATH", Value: "/etc/config/"},
						},
						VolumeMounts: []corev1.VolumeMount{{Name: "config", MountPath: "/etc/config/"}},
						Resources: corev1.ResourceRequirements{
							Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("10m"), corev1.ResourceMemory: resource.MustParse("32Mi")},
							Limits:   corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")},
						},
					}},
					Volumes: []corev1.Volume{{Name: "config", VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{LocalObjectReference: corev1.LocalObjectReference{Name: ebsConfigMap}}}}},
				},
			},
		}},
	}
	for i, c := range storageClasses {
		sc := &storagev1.StorageClass{TypeMeta: typeMeta("storage.k8s.io/v1", "StorageClass"), ObjectMeta: clusterMeta(c.Name),
			Provisioner:       EBSProvisioner,
			ReclaimPolicy:     ptr(c.Reclaim),
			VolumeBindingMode: ptr(storagev1.VolumeBindingWaitForFirstConsumer),
		}
		if i == 0 {
			sc.Annotations = map[string]string{defaultClassAnnotation: "true"}
		}
		objs = append(objs, sc)
	}
	return objs
}
