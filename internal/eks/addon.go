package eks

import (
	"context"
	"encoding/json"
	"fmt"

	appsv1 "k8s.io/api/apps/v1"
	corev1 "k8s.io/api/core/v1"
	rbacv1 "k8s.io/api/rbac/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/client-go/kubernetes"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/observability"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// AddonReconciler installs add-ons. Add-ons k3s already provides are
// records; the observability add-on is applied into the cluster.
type AddonReconciler struct {
	Instance string
	Store    *store.Store
	Clusters runtime.Clusters
	// Observability is false when the regional stack is off: the
	// observability add-on then fails, loudly.
	Observability bool
}

var _ reconcile.Reconciler = (*AddonReconciler)(nil)

const fieldManager = "cotton-cloud"

func (r *AddonReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	var spec model.EKSAddonSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return reconcile.Outcome{}, err
	}
	if model.Addons[spec.Name].Builtin {
		return reconcile.Outcome{}, nil
	}
	if spec.Name != model.AddonObservability {
		return reconcile.Outcome{}, fmt.Errorf("add-on %s is not served", spec.Name)
	}
	if !r.Observability {
		return reconcile.Outcome{}, fmt.Errorf("the observability stack is off (cotton serve -observability=false)")
	}
	cluster, err := r.Store.Get(model.KindEKSCluster, spec.Cluster)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if cluster.Phase == store.PhaseStopped {
		return reconcile.Outcome{Phase: store.PhaseStopped}, nil
	}
	if cluster.Phase != store.PhaseActive {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	kube, err := r.Clusters.Kube(ctx, model.K3dClusterName(r.Instance, spec.Cluster))
	if err != nil {
		return reconcile.Outcome{}, err
	}
	for _, obj := range observability.AddonObjects(spec.Cluster, observability.Env(cluster.Tags)) {
		if err := apply(ctx, kube, obj); err != nil {
			return reconcile.Outcome{}, err
		}
	}
	// Active once its pods run, which needs a node group.
	for _, name := range observability.AddonDeployments {
		d, err := kube.AppsV1().Deployments(observability.AddonNamespace).Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return reconcile.Outcome{}, err
		}
		if d.Status.ReadyReplicas < 1 {
			return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
		}
	}
	return reconcile.Outcome{}, nil
}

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
	case *rbacv1.ClusterRole:
		_, err = kube.RbacV1().ClusterRoles().Patch(ctx, o.Name, pt, body, opts)
	case *rbacv1.ClusterRoleBinding:
		_, err = kube.RbacV1().ClusterRoleBindings().Patch(ctx, o.Name, pt, body, opts)
	case *appsv1.Deployment:
		_, err = kube.AppsV1().Deployments(o.Namespace).Patch(ctx, o.Name, pt, body, opts)
	default:
		return fmt.Errorf("apply: unsupported object %T", obj)
	}
	if err != nil {
		return fmt.Errorf("apply %T: %w", obj, err)
	}
	return nil
}

// Finalize removes what the add-on installed, if its cluster still runs.
func (r *AddonReconciler) Finalize(ctx context.Context, o *store.Object) error {
	var spec model.EKSAddonSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return err
	}
	if spec.Name != model.AddonObservability {
		return nil
	}
	name := model.K3dClusterName(r.Instance, spec.Cluster)
	info, err := r.Clusters.Get(ctx, name)
	if err != nil {
		return err
	}
	if info == nil || !info.Running {
		return nil
	}
	kube, err := r.Clusters.Kube(ctx, name)
	if err != nil {
		return err
	}
	ignore := func(err error) error {
		if apierrors.IsNotFound(err) {
			return nil
		}
		return err
	}
	for _, n := range observability.AddonClusterObjects {
		if err := ignore(kube.RbacV1().ClusterRoleBindings().Delete(ctx, n, metav1.DeleteOptions{})); err != nil {
			return err
		}
		if err := ignore(kube.RbacV1().ClusterRoles().Delete(ctx, n, metav1.DeleteOptions{})); err != nil {
			return err
		}
	}
	return ignore(kube.CoreV1().Namespaces().Delete(ctx, observability.AddonNamespace, metav1.DeleteOptions{}))
}
