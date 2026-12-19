package eks

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"

	admissionregistrationv1 "k8s.io/api/admissionregistration/v1"
	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	storagev1 "k8s.io/api/storage/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"
)

// A manifest is the Kubernetes objects of an add-on, as typed objects with
// their TypeMeta set, in apply order.

// apply server-side applies one object.
func apply(ctx context.Context, kube kubernetes.Interface, obj any) error {
	body, err := json.Marshal(obj)
	if err != nil {
		return err
	}
	force := true
	opts := metav1.PatchOptions{FieldManager: fieldManager, Force: &force}
	pt := types.ApplyPatchType
	switch o := obj.(type) {
	case *corev1.Namespace:
		_, err = kube.CoreV1().Namespaces().Patch(ctx, o.Name, pt, body, opts)
	case *corev1.ServiceAccount:
		_, err = kube.CoreV1().ServiceAccounts(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *corev1.ConfigMap:
		_, err = kube.CoreV1().ConfigMaps(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *corev1.Secret:
		_, err = kube.CoreV1().Secrets(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *corev1.Service:
		_, err = kube.CoreV1().Services(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *rbacv1.ClusterRole:
		_, err = kube.RbacV1().ClusterRoles().Patch(ctx, o.Name, pt, body, opts)
	case *rbacv1.ClusterRoleBinding:
		_, err = kube.RbacV1().ClusterRoleBindings().Patch(ctx, o.Name, pt, body, opts)
	case *rbacv1.Role:
		_, err = kube.RbacV1().Roles(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *rbacv1.RoleBinding:
		_, err = kube.RbacV1().RoleBindings(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *appsv1.Deployment:
		_, err = kube.AppsV1().Deployments(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *appsv1.DaemonSet:
		_, err = kube.AppsV1().DaemonSets(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	case *storagev1.StorageClass:
		_, err = kube.StorageV1().StorageClasses().Patch(ctx, o.Name, pt, body, opts)
	case *admissionregistrationv1.MutatingWebhookConfiguration:
		_, err = kube.AdmissionregistrationV1().MutatingWebhookConfigurations().Patch(ctx, o.Name, pt, body, opts)
	default:
		return fmt.Errorf("apply: unsupported object %T", obj)
	}
	if err != nil {
		return fmt.Errorf("apply %T: %w", obj, err)
	}
	return nil
}

// remove deletes one object; a missing one is not an error.
func remove(ctx context.Context, kube kubernetes.Interface, obj any) error {
	var err error
	del := metav1.DeleteOptions{}
	switch o := obj.(type) {
	case *corev1.Namespace:
		err = kube.CoreV1().Namespaces().Delete(ctx, o.Name, del)
	case *corev1.ServiceAccount:
		err = kube.CoreV1().ServiceAccounts(o.Namespace).Delete(ctx, o.Name, del)
	case *corev1.ConfigMap:
		err = kube.CoreV1().ConfigMaps(o.Namespace).Delete(ctx, o.Name, del)
	case *corev1.Secret:
		err = kube.CoreV1().Secrets(o.Namespace).Delete(ctx, o.Name, del)
	case *corev1.Service:
		err = kube.CoreV1().Services(o.Namespace).Delete(ctx, o.Name, del)
	case *rbacv1.ClusterRole:
		err = kube.RbacV1().ClusterRoles().Delete(ctx, o.Name, del)
	case *rbacv1.ClusterRoleBinding:
		err = kube.RbacV1().ClusterRoleBindings().Delete(ctx, o.Name, del)
	case *rbacv1.Role:
		err = kube.RbacV1().Roles(o.Namespace).Delete(ctx, o.Name, del)
	case *rbacv1.RoleBinding:
		err = kube.RbacV1().RoleBindings(o.Namespace).Delete(ctx, o.Name, del)
	case *appsv1.Deployment:
		err = kube.AppsV1().Deployments(o.Namespace).Delete(ctx, o.Name, del)
	case *appsv1.DaemonSet:
		err = kube.AppsV1().DaemonSets(o.Namespace).Delete(ctx, o.Name, del)
	case *storagev1.StorageClass:
		err = kube.StorageV1().StorageClasses().Delete(ctx, o.Name, del)
	case *admissionregistrationv1.MutatingWebhookConfiguration:
		err = kube.AdmissionregistrationV1().MutatingWebhookConfigurations().Delete(ctx, o.Name, del)
	default:
		return fmt.Errorf("remove: unsupported object %T", obj)
	}
	if err != nil && !apierrors.IsNotFound(err) {
		return fmt.Errorf("remove %T: %w", obj, err)
	}
	return nil
}

// ready reports whether every Deployment and DaemonSet of a manifest runs.
// A DaemonSet with no node to run on is not ready.
func ready(ctx context.Context, kube kubernetes.Interface, objs []any) (bool, error) {
	for _, obj := range objs {
		switch o := obj.(type) {
		case *appsv1.Deployment:
			d, err := kube.AppsV1().Deployments(o.Namespace).Get(ctx, o.Name, metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			if d.Status.ReadyReplicas < 1 {
				return false, nil
			}
		case *appsv1.DaemonSet:
			d, err := kube.AppsV1().DaemonSets(o.Namespace).Get(ctx, o.Name, metav1.GetOptions{})
			if err != nil {
				return false, err
			}
			if d.Status.DesiredNumberScheduled < 1 || d.Status.NumberReady < d.Status.DesiredNumberScheduled {
				return false, nil
			}
		}
	}
	return true, nil
}

func typeMeta(apiVersion, kind string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: apiVersion, Kind: kind}
}

func ptr[T any](v T) *T { return &v }

// tolerateAll lets a system pod run on any node, tainted or not, as EKS
// add-ons do.
var tolerateAll = []corev1.Toleration{{Operator: corev1.TolerationOpExists}}

// hash is a short digest of a configuration, as a pod template
// annotation: pods restart when it changes.
func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}

// ApplyObjects server-side applies objects in order.
func ApplyObjects(ctx context.Context, kube kubernetes.Interface, objs []any) error {
	for _, o := range objs {
		if err := apply(ctx, kube, o); err != nil {
			return err
		}
	}
	return nil
}

// RemoveObjects deletes objects in reverse order; missing ones are fine.
func RemoveObjects(ctx context.Context, kube kubernetes.Interface, objs []any) error {
	for i := len(objs) - 1; i >= 0; i-- {
		if err := remove(ctx, kube, objs[i]); err != nil {
			return err
		}
	}
	return nil
}
