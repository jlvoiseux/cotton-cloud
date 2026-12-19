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

// resourceClient is the typed client of one kind of object, reduced to
// what a manifest needs.
type resourceClient struct {
	patch  func(ctx context.Context, name string, body []byte, opts metav1.PatchOptions) error
	delete func(ctx context.Context, name string, opts metav1.DeleteOptions) error
}

type typedClient[T any] interface {
	Patch(ctx context.Context, name string, pt types.PatchType, data []byte, opts metav1.PatchOptions, subresources ...string) (T, error)
	Delete(ctx context.Context, name string, opts metav1.DeleteOptions) error
}

func typed[T any](c typedClient[T]) resourceClient {
	return resourceClient{
		patch: func(ctx context.Context, name string, body []byte, opts metav1.PatchOptions) error {
			_, err := c.Patch(ctx, name, types.ApplyPatchType, body, opts)
			return err
		},
		delete: c.Delete,
	}
}

// clientFor returns the client of obj's kind, for obj's namespace.
func clientFor(kube kubernetes.Interface, obj any) (resourceClient, error) {
	switch o := obj.(type) {
	case *corev1.Namespace:
		return typed(kube.CoreV1().Namespaces()), nil
	case *corev1.ServiceAccount:
		return typed(kube.CoreV1().ServiceAccounts(o.Namespace)), nil
	case *corev1.ConfigMap:
		return typed(kube.CoreV1().ConfigMaps(o.Namespace)), nil
	case *corev1.Secret:
		return typed(kube.CoreV1().Secrets(o.Namespace)), nil
	case *corev1.Service:
		return typed(kube.CoreV1().Services(o.Namespace)), nil
	case *rbacv1.ClusterRole:
		return typed(kube.RbacV1().ClusterRoles()), nil
	case *rbacv1.ClusterRoleBinding:
		return typed(kube.RbacV1().ClusterRoleBindings()), nil
	case *rbacv1.Role:
		return typed(kube.RbacV1().Roles(o.Namespace)), nil
	case *rbacv1.RoleBinding:
		return typed(kube.RbacV1().RoleBindings(o.Namespace)), nil
	case *appsv1.Deployment:
		return typed(kube.AppsV1().Deployments(o.Namespace)), nil
	case *appsv1.DaemonSet:
		return typed(kube.AppsV1().DaemonSets(o.Namespace)), nil
	case *storagev1.StorageClass:
		return typed(kube.StorageV1().StorageClasses()), nil
	case *admissionregistrationv1.MutatingWebhookConfiguration:
		return typed(kube.AdmissionregistrationV1().MutatingWebhookConfigurations()), nil
	}
	return resourceClient{}, fmt.Errorf("unsupported object %T", obj)
}

// ApplyObjects server-side applies objects in order.
func ApplyObjects(ctx context.Context, kube kubernetes.Interface, objs []any) error {
	force := true
	opts := metav1.PatchOptions{FieldManager: fieldManager, Force: &force}
	for _, obj := range objs {
		c, err := clientFor(kube, obj)
		if err != nil {
			return fmt.Errorf("apply: %w", err)
		}
		body, err := json.Marshal(obj)
		if err != nil {
			return err
		}
		if err := c.patch(ctx, obj.(metav1.Object).GetName(), body, opts); err != nil {
			return fmt.Errorf("apply %T: %w", obj, err)
		}
	}
	return nil
}

// RemoveObjects deletes objects in reverse order; missing ones are fine.
func RemoveObjects(ctx context.Context, kube kubernetes.Interface, objs []any) error {
	for i := len(objs) - 1; i >= 0; i-- {
		c, err := clientFor(kube, objs[i])
		if err != nil {
			return fmt.Errorf("remove: %w", err)
		}
		err = c.delete(ctx, objs[i].(metav1.Object).GetName(), metav1.DeleteOptions{})
		if err != nil && !apierrors.IsNotFound(err) {
			return fmt.Errorf("remove %T: %w", objs[i], err)
		}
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

// TypeMeta is an object's kind, which a manifest's objects must carry.
func TypeMeta(apiVersion, kind string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: apiVersion, Kind: kind}
}

// Ptr points at a copy of v, for optional fields.
func Ptr[T any](v T) *T { return &v }

// tolerateAll lets a system pod run on any node, tainted or not, as EKS
// add-ons do.
var tolerateAll = []corev1.Toleration{{Operator: corev1.TolerationOpExists}}

// hash is a short digest of a configuration, as a pod template
// annotation: pods restart when it changes.
func hash(s string) string {
	sum := sha256.Sum256([]byte(s))
	return hex.EncodeToString(sum[:8])
}
