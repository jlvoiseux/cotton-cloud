package eks

import (
	"context"
	"errors"
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/observability"
	"github.com/jlvoiseux/cotton_cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// AddonReconciler installs add-ons. Add-ons k3s already provides are
// records; the others are applied into the cluster.
type AddonReconciler struct {
	Instance string
	Store    *store.Store
	Clusters runtime.Clusters
	// Observability is false when the regional stack is off: the
	// observability add-on then fails, loudly.
	Observability bool
	// PodIdentity is where clusters find Cotton Cloud's webhook and API,
	// nil until they listen.
	PodIdentity *PodIdentityConfig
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
	cluster, err := r.Store.Get(model.KindEKSCluster, spec.Cluster)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	objs, err := r.objects(spec, cluster)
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
	if err := ApplyObjects(ctx, kube, objs); err != nil {
		return reconcile.Outcome{}, err
	}
	// Active once its pods run, which needs a node to run on.
	ok, err := ready(ctx, kube, objs)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if !ok {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	return reconcile.Outcome{}, nil
}

// objects are what an add-on installs in its cluster.
func (r *AddonReconciler) objects(spec model.EKSAddonSpec, cluster *store.Object) ([]any, error) {
	switch spec.Name {
	case model.AddonObservability:
		if !r.Observability {
			return nil, fmt.Errorf("the observability stack is off (cotton serve -observability=false)")
		}
	case model.AddonPodIdentity:
		if r.PodIdentity == nil || r.PodIdentity.WebhookURL == "" {
			return nil, fmt.Errorf("the pod identity webhook is not running yet")
		}
	}
	return addonObjects(spec, cluster, r.PodIdentity)
}

// addonObjects are an add-on's objects. Removing them needs their names
// only, which do not depend on cfg.
func addonObjects(spec model.EKSAddonSpec, cluster *store.Object, cfg *PodIdentityConfig) ([]any, error) {
	switch spec.Name {
	case model.AddonObservability:
		return observability.AddonObjects(spec.Cluster, model.Env(cluster.Tags)), nil
	case model.AddonEBSCSI:
		return ebsObjects(), nil
	case model.AddonPodIdentity:
		if cfg == nil {
			cfg = &PodIdentityConfig{}
		}
		return podIdentityObjects(cfg, spec.Cluster), nil
	}
	return nil, fmt.Errorf("add-on %s is not served", spec.Name)
}

// Finalize removes what the add-on installed. Objects go with their
// cluster when it is deleted; otherwise the cluster must run for them to
// be removed, and Finalize fails, to be retried, until it does.
func (r *AddonReconciler) Finalize(ctx context.Context, o *store.Object) error {
	var spec model.EKSAddonSpec
	if err := o.DecodeSpec(&spec); err != nil {
		return err
	}
	if model.Addons[spec.Name].Builtin {
		return nil
	}
	cluster, err := r.Store.Get(model.KindEKSCluster, spec.Cluster)
	var nf *apierr.NotFoundError
	if errors.As(err, &nf) {
		return nil
	} else if err != nil {
		return err
	}
	if cluster.Deleting {
		return nil
	}
	objs, err := addonObjects(spec, cluster, nil)
	if err != nil {
		return err
	}
	name := model.K3dClusterName(r.Instance, spec.Cluster)
	info, err := r.Clusters.Get(ctx, name)
	if err != nil {
		return err
	}
	if info == nil {
		return nil // gone with its cluster
	}
	if !info.Running {
		return fmt.Errorf("cluster %s is not running: add-on %s is removed once it is", spec.Cluster, spec.Name)
	}
	kube, err := r.Clusters.Kube(ctx, name)
	if err != nil {
		return err
	}
	return RemoveObjects(ctx, kube, objs)
}
