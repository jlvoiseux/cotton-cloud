package usage

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func openStore(t *testing.T) *store.Store {
	t.Helper()
	st, err := store.Open(filepath.Join(t.TempDir(), "state.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { st.Close() })
	return st
}

func line(r Report, name string) Line {
	for _, l := range r.Lines {
		if l.Name == name {
			return l
		}
	}
	return Line{}
}

func TestSample(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	docker := runtime.NewFakeDocker()
	docker.EnsureContainer(ctx, runtime.ContainerSpec{Name: "cc-s3", Image: "seaweed"})
	docker.EnsureContainer(ctx, runtime.ContainerSpec{Name: "cc-dev-ng-1", Image: "k3s"})
	for _, c := range []string{"dev", "off", "uncapped"} {
		docker.EnsureContainer(ctx, runtime.ContainerSpec{Name: model.K3dServerName("cc", c), Image: "k3s"})
		st.Create(model.KindEKSCluster, c, "", map[string]any{}, nil)
	}
	docker.FakeStats = map[string]runtime.ContainerStats{
		"k3d-cc-dev-server-0":      {Name: "k3d-cc-dev-server-0", Running: true, MemLimit: 2 << 30},
		"k3d-cc-off-server-0":      {Name: "k3d-cc-off-server-0"},
		"k3d-cc-uncapped-server-0": {Name: "k3d-cc-uncapped-server-0", Running: true, MemLimit: uint64(runtime.FakeVM.MemBytes)},
		"cc-s3":                    {Name: "cc-s3", Running: true, MemBytes: 100 << 20},
		"cc-dev-ng-1":              {Name: "cc-dev-ng-1", Running: true, MemBytes: 900 << 20},
	}
	docker.ExecOutput = map[string]string{"df": "Filesystem 1024-blocks Used Available Capacity Mounted on\n/dev/vda1 62914560 10485760 52428800 17% /data\n"}
	docker.FakeDisk = runtime.DiskUsage{ImagesBytes: 5 << 30, Volumes: map[string]int64{
		"cc-dev-ebs": 3 << 30, "cc-ecr-data": 2 << 30, "cc-mirror-docker-data": 1 << 30, "cc-s3-data": 9 << 30, "other-x": 7 << 30}}

	ng, _ := st.Create(model.KindEKSNodegroup, "dev/ng", "dev", map[string]any{}, nil)
	st.UpdateStatus(ng.Kind, ng.ID, store.StatusUpdate{Phase: store.PhaseActive,
		Status: model.EKSNodegroupStatus{MemoryBytes: 2 << 30, Nodes: []string{"a", "b"}}})
	db, _ := st.Create(model.KindDBInstance, "db", "", map[string]any{}, nil)
	st.UpdateStatus(db.Kind, db.ID, store.StatusUpdate{Phase: store.PhaseActive, Status: model.DBStatus{MemoryBytes: 512 << 20}})

	s := &Sampler{Instance: "cc", Store: st, Docker: docker,
		Buckets:       func(context.Context) (map[string]int64, error) { return map[string]int64{"a": 10, "b": 30}, nil },
		DiskContainer: func() string { return "cc-s3" },
		MinMemory:     64 << 30, MinDisk: 100 << 30}
	s.Sample(ctx)
	r := s.Report()
	want := map[string]int64{
		"vm-memory": 1000 << 20, "vm-disk": 10 << 30, "volumes": 3 << 30, "images": 8 << 30,
		"buckets": 40, "node-memory": 6 << 30, "db-memory": 512 << 20,
	}
	for name, used := range want {
		if l := line(r, name); !l.Known || l.Used != used {
			t.Errorf("%s = %+v, want %d", name, l, used)
		}
	}
	if l := line(r, "st1"); l.Known {
		t.Errorf("st1 measured without a folder: %+v", l)
	}
	if r.VM.DiskBytes != 60<<30 {
		t.Errorf("disk size %d", r.VM.DiskBytes)
	}
	if len(r.Warnings) != 2 {
		t.Errorf("warnings %q, want memory and disk", r.Warnings)
	}
	if l := line(r, "volumes"); l.Over() || l.Target != 200*model.GiB {
		t.Errorf("volumes %+v", l)
	}

	if err := SetTarget(st, "volumes", 1<<30); err != nil {
		t.Fatal(err)
	}
	if err := SetTarget(st, "volumes", 2<<30); err != nil {
		t.Fatal(err)
	}
	if l := line(s.Report(), "volumes"); !l.Over() || l.Target != 2<<30 {
		t.Errorf("volumes after target %+v", l)
	}
	if err := SetTarget(st, "nope", 1); err == nil {
		t.Error("unknown line accepted")
	}
}

func TestParseDF(t *testing.T) {
	size, used, err := parseDF("Filesystem 1024-blocks Used Available Capacity Mounted on\noverlay 2048 1024 1024 50% /\n")
	if err != nil || size != 2<<20 || used != 1<<20 {
		t.Errorf("%d %d %v", size, used, err)
	}
	if _, _, err := parseDF("garbage"); err == nil {
		t.Error("garbage parsed")
	}
}

func TestOrphans(t *testing.T) {
	ctx := context.Background()
	st := openStore(t)
	docker := runtime.NewFakeDocker()
	clusters := runtime.NewFakeClusters()
	dir := t.TempDir()
	for _, v := range []string{"cc-live-ebs-retain", "cc-gone-ebs-retain", "cc-gone-ebs", "cc-s3-data"} {
		docker.Volumes[v] = true
	}
	for _, c := range []string{"live", "gone"} {
		os.MkdirAll(model.ST1Dir(dir, "cc", c), 0o755)
	}
	os.WriteFile(filepath.Join(model.ST1Dir(dir, "cc", "gone"), "depot"), []byte("12345"), 0o644)

	live, _ := st.Create(model.KindEKSCluster, "live", "", map[string]any{}, nil)
	st.UpdateStatus(live.Kind, live.ID, store.StatusUpdate{Phase: store.PhaseActive})
	clusters.Create(ctx, runtime.ClusterSpec{Name: model.K3dClusterName("cc", "live")})
	kube, _ := clusters.Kube(ctx, model.K3dClusterName("cc", "live"))
	for name, phase := range map[string]corev1.PersistentVolumePhase{"pv-bound": corev1.VolumeBound, "pv-released": corev1.VolumeReleased} {
		kube.CoreV1().PersistentVolumes().Create(ctx, &corev1.PersistentVolume{
			ObjectMeta: metav1.ObjectMeta{Name: name},
			Spec: corev1.PersistentVolumeSpec{StorageClassName: "gp3-retain",
				PersistentVolumeReclaimPolicy: corev1.PersistentVolumeReclaimRetain,
				Capacity:                      corev1.ResourceList{corev1.ResourceStorage: resource.MustParse("1Gi")},
				ClaimRef:                      &corev1.ObjectReference{Namespace: "p4", Name: "depot"}},
			Status: corev1.PersistentVolumeStatus{Phase: phase},
		}, metav1.CreateOptions{})
	}

	o := &Orphans{Instance: "cc", Store: st, Docker: docker, Clusters: clusters, VolumesDir: dir}
	list, err := o.List(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 3 {
		t.Fatalf("orphans %+v", list)
	}
	got := map[string]Orphan{}
	for _, or := range list {
		got[or.Kind] = or
	}
	if got[OrphanRetainVolume].Name != "cc-gone-ebs-retain" || got[OrphanST1].Size != 5 ||
		got[OrphanReleasedPV].Name != "live/pv-released" || got[OrphanReleasedPV].Size != 1<<30 {
		t.Errorf("orphans %+v", got)
	}

	if err := o.Delete(ctx, OrphanRetainVolume, "cc-live-ebs-retain"); err == nil {
		t.Error("deleted a volume in use")
	}
	for _, or := range list {
		if err := o.Delete(ctx, or.Kind, or.Name); err != nil {
			t.Fatal(err)
		}
	}
	if docker.Volumes["cc-gone-ebs-retain"] || !docker.Volumes["cc-live-ebs-retain"] {
		t.Errorf("volumes %v", docker.Volumes)
	}
	if _, err := os.Stat(model.ST1Dir(dir, "cc", "gone")); !os.IsNotExist(err) {
		t.Error("st1 folder kept")
	}
	pv, _ := kube.CoreV1().PersistentVolumes().Get(ctx, "pv-released", metav1.GetOptions{})
	if pv.Spec.PersistentVolumeReclaimPolicy != corev1.PersistentVolumeReclaimDelete {
		t.Error("released volume not handed to the provisioner")
	}
}
