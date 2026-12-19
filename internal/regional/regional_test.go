package regional

import (
	"context"
	"errors"
	"strconv"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func testSet() *Set {
	return &Set{Instance: "t", Services: map[string]Service{
		"s3": {Name: "s3", Image: "seaweed", ContainerPort: 8333, Hostname: "s3.cotton.internal"},
	}}
}

func TestReconcileCreatesAndRepairs(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	set := testSet()
	set.Ensure(st)
	d := runtime.NewFakeDocker()
	r := &Reconciler{Set: set, Docker: d}
	o, _ := st.Get(Kind, "s3")

	out, err := r.Reconcile(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	status := out.Status.(Status)
	if status.NetworkEndpoint != "http://s3.cotton.internal:8333" || status.HostEndpoint == "" {
		t.Errorf("status = %+v", status)
	}
	c := d.Container("t-s3")
	if c == nil || c.Spec.Labels[runtime.LabelInstance] != "t" || len(c.Networks["t-regional"]) == 0 {
		t.Fatalf("container = %+v", c)
	}

	// A stopped container is started again; it is not recreated.
	d.Stop("t-s3")
	if _, err := r.Reconcile(context.Background(), o); err != nil {
		t.Fatal(err)
	}
	if c := d.Container("t-s3"); !c.Running || c.Created != 1 {
		t.Errorf("after repair: running %v created %d", c.Running, c.Created)
	}

	// A removed container comes back.
	d.RemoveContainer(context.Background(), "t-s3")
	r.Reconcile(context.Background(), o)
	if d.Container("t-s3") == nil {
		t.Error("removed container not recreated")
	}
}

func TestReconcileReportsDockerErrors(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	set := testSet()
	set.Ensure(st)
	d := runtime.NewFakeDocker()
	d.Fail = errors.New("docker down")
	o, _ := st.Get(Kind, "s3")
	if _, err := (&Reconciler{Set: set, Docker: d}).Reconcile(context.Background(), o); err == nil {
		t.Error("no error while Docker is down")
	}
}

func TestFinalizeRemovesContainer(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	set := testSet()
	set.Ensure(st)
	d := runtime.NewFakeDocker()
	r := &Reconciler{Set: set, Docker: d}
	o, _ := st.Get(Kind, "s3")
	r.Reconcile(context.Background(), o)
	if err := r.Finalize(context.Background(), o); err != nil || d.Container("t-s3") != nil {
		t.Errorf("finalize: err %v, container %v", err, d.Container("t-s3"))
	}
}

func TestReconcilePublishesExtraPorts(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	set := testSet()
	svc := set.Services["s3"]
	svc.ExtraPorts = map[string]int{"filer": 8888}
	set.Services["s3"] = svc
	set.Ensure(st)
	d := runtime.NewFakeDocker()
	o, _ := st.Get(Kind, "s3")
	out, err := (&Reconciler{Set: set, Docker: d}).Reconcile(context.Background(), o)
	if err != nil {
		t.Fatal(err)
	}
	c := d.Container("t-s3")
	want := "http://localhost:" + strconv.Itoa(c.Ports["8888/tcp"])
	if got := out.Status.(Status).Extra["filer"]; c.Ports["8888/tcp"] == 0 || got != want {
		t.Errorf("filer endpoint = %q, want %q", got, want)
	}
}

// A paused service's container is left stopped until it resumes.
func TestPause(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	set := testSet()
	set.Ensure(st)
	d := runtime.NewFakeDocker()
	r := &Reconciler{Set: set, Docker: d}
	o, _ := st.Get(Kind, "s3")
	r.Reconcile(context.Background(), o)

	resume := set.Pause("s3")
	d.Stop("t-s3")
	if out, err := r.Reconcile(context.Background(), o); err != nil || out.Phase != store.PhasePending || out.RequeueAfter == 0 {
		t.Errorf("paused pass: %+v, %v", out, err)
	}
	if d.Container("t-s3").Running {
		t.Fatal("paused container started")
	}
	resume()
	if _, err := r.Reconcile(context.Background(), o); err != nil || !d.Container("t-s3").Running {
		t.Errorf("resumed: running %v, %v", d.Container("t-s3").Running, err)
	}
}
