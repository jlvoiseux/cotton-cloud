package usage

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Orphan kinds.
const (
	// OrphanRetainVolume is a cluster's gp3-retain Docker volume whose
	// cluster was deleted.
	OrphanRetainVolume = "docker-volume"
	// OrphanST1 is a cluster's st1 folder on the Mac whose cluster was
	// deleted.
	OrphanST1 = "st1-folder"
	// OrphanReleasedPV is a retained volume whose claim was deleted, in a
	// cluster that still runs: its data is still on the cluster's storage.
	OrphanReleasedPV = "released-pv"
)

// Orphan is storage that nothing uses any more, kept because its class
// retains data. Deleting it frees the space for good.
type Orphan struct {
	Kind    string
	Name    string // volume name, folder path, or <cluster>/<pv>
	Cluster string
	Class   string
	Size    int64 // -1 when unknown
	Detail  string
}

// Orphans finds orphaned storage.
type Orphans struct {
	Instance   string
	Store      *store.Store
	Docker     runtime.Docker
	Clusters   runtime.Clusters
	VolumesDir string
	// VolumeSizes is the size of each Docker volume, as last measured: a
	// page listing orphans must not measure every volume. May be nil.
	VolumeSizes func() map[string]int64
}

func (o *Orphans) clusters() (map[string]*store.Object, error) {
	objs, err := o.Store.List(model.KindEKSCluster)
	if err != nil {
		return nil, err
	}
	out := map[string]*store.Object{}
	for _, c := range objs {
		out[c.ID] = c
	}
	return out, nil
}

// List lists orphaned storage, by kind then name.
func (o *Orphans) List(ctx context.Context) ([]Orphan, error) {
	clusters, err := o.clusters()
	if err != nil {
		return nil, err
	}
	var out []Orphan
	vols, err := o.Docker.ListVolumes(ctx, o.Instance+"-")
	if err != nil {
		return nil, err
	}
	var sizes map[string]int64
	if o.VolumeSizes != nil {
		sizes = o.VolumeSizes()
	}
	for _, v := range vols {
		cl, ok := model.RetainVolumeCluster(o.Instance, v)
		if !ok || clusters[cl] != nil {
			continue
		}
		size, known := sizes[v]
		if !known {
			size = -1
		}
		out = append(out, Orphan{Kind: OrphanRetainVolume, Name: v, Cluster: cl, Class: model.StorageClassGP3Retain, Size: size})
	}
	if o.VolumesDir != "" {
		entries, _ := os.ReadDir(filepath.Join(o.VolumesDir, o.Instance))
		for _, e := range entries {
			if !e.IsDir() || clusters[e.Name()] != nil {
				continue
			}
			dir := model.ST1Dir(o.VolumesDir, o.Instance, e.Name())
			if _, err := os.Stat(dir); err != nil {
				continue
			}
			out = append(out, Orphan{Kind: OrphanST1, Name: dir, Cluster: e.Name(), Class: model.StorageClassST1, Size: DirSize(dir)})
		}
	}
	for id, c := range clusters {
		if c.Phase != store.PhaseActive || o.Clusters == nil {
			continue
		}
		kube, err := o.Clusters.Kube(ctx, model.K3dClusterName(o.Instance, id))
		if err != nil {
			continue
		}
		pvs, err := kube.CoreV1().PersistentVolumes().List(ctx, metav1.ListOptions{})
		if err != nil {
			continue
		}
		for _, pv := range pvs.Items {
			if pv.Status.Phase != corev1.VolumeReleased {
				continue
			}
			detail := ""
			if ref := pv.Spec.ClaimRef; ref != nil {
				detail = "was " + ref.Namespace + "/" + ref.Name
			}
			size := int64(-1)
			if q, ok := pv.Spec.Capacity[corev1.ResourceStorage]; ok {
				size = q.Value()
			}
			out = append(out, Orphan{Kind: OrphanReleasedPV, Name: id + "/" + pv.Name, Cluster: id, Class: pv.Spec.StorageClassName, Size: size, Detail: detail})
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Kind != out[j].Kind {
			return out[i].Kind < out[j].Kind
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

// Delete deletes one orphan, found again by kind and name so that only
// storage that is still orphaned goes.
func (o *Orphans) Delete(ctx context.Context, kind, name string) error {
	list, err := o.List(ctx)
	if err != nil {
		return err
	}
	for _, or := range list {
		if or.Kind != kind || or.Name != name {
			continue
		}
		switch kind {
		case OrphanRetainVolume:
			return o.Docker.RemoveVolume(ctx, name)
		case OrphanST1:
			if err := os.RemoveAll(name); err != nil {
				return err
			}
			os.Remove(filepath.Dir(name)) // the cluster's folder, if empty
			return nil
		case OrphanReleasedPV:
			kube, err := o.Clusters.Kube(ctx, model.K3dClusterName(o.Instance, or.Cluster))
			if err != nil {
				return err
			}
			// Deleting a Released PV of a Retain class leaves its folder:
			// switch it to Delete first so the provisioner removes the data.
			pvName := name[len(or.Cluster)+1:]
			pv, err := kube.CoreV1().PersistentVolumes().Get(ctx, pvName, metav1.GetOptions{})
			if err != nil {
				return err
			}
			pv.Spec.PersistentVolumeReclaimPolicy = corev1.PersistentVolumeReclaimDelete
			if _, err := kube.CoreV1().PersistentVolumes().Update(ctx, pv, metav1.UpdateOptions{}); err != nil {
				return err
			}
			return nil
		}
	}
	return fmt.Errorf("no orphaned %s %q", kind, name)
}

// DirSize sums the sizes of the files under dir.
func DirSize(dir string) int64 {
	var total int64
	filepath.WalkDir(dir, func(_ string, d fs.DirEntry, err error) error {
		if err == nil && !d.IsDir() {
			if info, err := d.Info(); err == nil {
				total += info.Size()
			}
		}
		return nil
	})
	return total
}
