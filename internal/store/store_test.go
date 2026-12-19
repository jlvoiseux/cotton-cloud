package store

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sync"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
)

type vpcSpec struct {
	CIDR string `json:"cidr"`
}

func openTemp(t *testing.T) (*Store, string) {
	t.Helper()
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := Open(path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	t.Cleanup(func() { s.Close() })
	return s, path
}

func TestCreateGetRoundTrip(t *testing.T) {
	s, _ := openTemp(t)
	o, err := s.Create("vpc", "vpc-1", "", vpcSpec{CIDR: "10.0.0.0/16"}, map[string]string{"Name": "dev"})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if o.Phase != PhasePending || o.Generation != 1 || o.ObservedGeneration != 0 {
		t.Errorf("new object = phase %q gen %d observed %d", o.Phase, o.Generation, o.ObservedGeneration)
	}
	var spec vpcSpec
	if err := o.DecodeSpec(&spec); err != nil || spec.CIDR != "10.0.0.0/16" {
		t.Errorf("spec = %+v, err %v", spec, err)
	}
	if o.Tags["Name"] != "dev" {
		t.Errorf("tags = %v", o.Tags)
	}
}

func TestCreateTwiceIsAlreadyExists(t *testing.T) {
	s, _ := openTemp(t)
	s.Create("vpc", "vpc-1", "", vpcSpec{}, nil)
	_, err := s.Create("vpc", "vpc-1", "", vpcSpec{}, nil)
	var ae *apierr.AlreadyExistsError
	if !errors.As(err, &ae) {
		t.Fatalf("err = %v, want AlreadyExistsError", err)
	}
}

func TestGetMissingIsNotFound(t *testing.T) {
	s, _ := openTemp(t)
	_, err := s.Get("vpc", "vpc-missing")
	var nf *apierr.NotFoundError
	if !errors.As(err, &nf) {
		t.Fatalf("err = %v, want NotFoundError", err)
	}
	if err := s.UpdateSpec("vpc", "vpc-missing", vpcSpec{}); !errors.As(err, &nf) {
		t.Fatalf("UpdateSpec err = %v, want NotFoundError", err)
	}
}

func TestSurvivesReopen(t *testing.T) {
	s, path := openTemp(t)
	s.Create("eks-cluster", "dev", "", map[string]string{"version": "1.33"}, nil)
	s.UpdateStatus("eks-cluster", "dev", StatusUpdate{Phase: PhaseActive, Status: map[string]string{"endpoint": "https://127.0.0.1:6443"}, ObservedGeneration: 1})
	s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer s2.Close()
	o, err := s2.Get("eks-cluster", "dev")
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	var status map[string]string
	o.DecodeStatus(&status)
	if o.Phase != PhaseActive || status["endpoint"] != "https://127.0.0.1:6443" || o.ObservedGeneration != 1 {
		t.Errorf("after reopen: phase %q status %v observed %d", o.Phase, status, o.ObservedGeneration)
	}
}

func TestUpdateSpecBumpsGenerationOnlyOnChange(t *testing.T) {
	s, _ := openTemp(t)
	s.Create("vpc", "vpc-1", "", vpcSpec{CIDR: "10.0.0.0/16"}, nil)
	var notified int
	s.Subscribe(func(Key) { notified++ })

	s.UpdateSpec("vpc", "vpc-1", vpcSpec{CIDR: "10.0.0.0/16"})
	o, _ := s.Get("vpc", "vpc-1")
	if o.Generation != 1 || notified != 0 {
		t.Errorf("unchanged spec: generation %d notified %d, want 1 and 0", o.Generation, notified)
	}

	s.UpdateSpec("vpc", "vpc-1", vpcSpec{CIDR: "10.1.0.0/16"})
	o, _ = s.Get("vpc", "vpc-1")
	if o.Generation != 2 || notified != 1 {
		t.Errorf("changed spec: generation %d notified %d, want 2 and 1", o.Generation, notified)
	}
}

func TestUpdateStatusKeepsStatusWhenNil(t *testing.T) {
	s, _ := openTemp(t)
	s.Create("vpc", "vpc-1", "", vpcSpec{}, nil)
	s.UpdateStatus("vpc", "vpc-1", StatusUpdate{Phase: PhaseActive, Status: map[string]string{"network": "cotton-vpc-1"}, ObservedGeneration: 1})
	s.UpdateStatus("vpc", "vpc-1", StatusUpdate{Phase: PhaseFailed, Message: "docker down"})

	o, _ := s.Get("vpc", "vpc-1")
	var status map[string]string
	o.DecodeStatus(&status)
	if o.Phase != PhaseFailed || o.Message != "docker down" || status["network"] != "cotton-vpc-1" || o.ObservedGeneration != 1 {
		t.Errorf("got phase %q message %q status %v observed %d", o.Phase, o.Message, status, o.ObservedGeneration)
	}
}

func TestStatusUpdatesDoNotNotify(t *testing.T) {
	s, _ := openTemp(t)
	var keys []Key
	s.Subscribe(func(k Key) { keys = append(keys, k) })
	s.Create("vpc", "vpc-1", "", vpcSpec{}, nil)
	s.UpdateStatus("vpc", "vpc-1", StatusUpdate{Phase: PhaseActive})
	s.SetTags("vpc", "vpc-1", map[string]string{"a": "b"})
	s.MarkDeleting("vpc", "vpc-1")
	if len(keys) != 2 || keys[0] != (Key{"vpc", "vpc-1"}) {
		t.Errorf("notifications = %v, want create and delete only", keys)
	}
}

func TestDeleteLifecycle(t *testing.T) {
	s, _ := openTemp(t)
	s.Create("vpc", "vpc-1", "", vpcSpec{}, nil)
	if err := s.MarkDeleting("vpc", "vpc-1"); err != nil {
		t.Fatal(err)
	}
	o, _ := s.Get("vpc", "vpc-1")
	if !o.Deleting || o.Phase != PhaseDeleting {
		t.Errorf("after MarkDeleting: deleting %v phase %q", o.Deleting, o.Phase)
	}
	if err := s.Remove("vpc", "vpc-1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.Get("vpc", "vpc-1"); err == nil {
		t.Error("object still there after Remove")
	}
}

func TestStatusUpdateDoesNotResurrectDeletingObject(t *testing.T) {
	s, _ := openTemp(t)
	s.Create("vpc", "vpc-1", "", vpcSpec{}, nil)
	s.MarkDeleting("vpc", "vpc-1")
	s.UpdateStatus("vpc", "vpc-1", StatusUpdate{Phase: PhaseActive})
	if o, _ := s.Get("vpc", "vpc-1"); o.Phase != PhaseDeleting {
		t.Errorf("phase = %q, want deleting", o.Phase)
	}
}

func TestListChildren(t *testing.T) {
	s, _ := openTemp(t)
	s.Create("eks-nodegroup", "dev/system", "dev", nil, nil)
	s.Create("eks-nodegroup", "dev/games", "dev", nil, nil)
	s.Create("eks-nodegroup", "prod/system", "prod", nil, nil)
	children, err := s.ListChildren("eks-nodegroup", "dev")
	if err != nil || len(children) != 2 {
		t.Fatalf("children of dev = %d (%v), want 2", len(children), err)
	}
	all, _ := s.ListAll()
	if len(all) != 3 {
		t.Errorf("ListAll = %d, want 3", len(all))
	}
}

func TestConcurrentWriters(t *testing.T) {
	s, _ := openTemp(t)
	var wg sync.WaitGroup
	for i := 0; i < 20; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			id := fmt.Sprintf("subnet-%d", i)
			if _, err := s.Create("subnet", id, "vpc-1", vpcSpec{}, nil); err != nil {
				t.Errorf("Create %s: %v", id, err)
			}
			for j := 0; j < 10; j++ {
				s.UpdateStatus("subnet", id, StatusUpdate{Phase: PhaseActive, Status: map[string]int{"n": j}})
			}
		}(i)
	}
	wg.Wait()
	objs, _ := s.List("subnet")
	if len(objs) != 20 {
		t.Errorf("List = %d, want 20", len(objs))
	}
}

// A delete call reports the object it marked, even once a finalizer
// removed it.
func TestRefreshAfterRemoval(t *testing.T) {
	s, _ := openTemp(t)
	o, _ := s.Create("rds-instance", "docdb-0", "", vpcSpec{}, nil)
	s.MarkDeleting(o.Kind, o.ID)
	if got := s.Refresh(o); !got.Deleting || got.Phase != PhaseDeleting {
		t.Errorf("marked: %+v", got)
	}
	s.Remove(o.Kind, o.ID)
	got := s.Refresh(o)
	if got == nil || !got.Deleting || got.Phase != PhaseDeleting || got.ID != "docdb-0" || o.Deleting {
		t.Errorf("removed: %+v (original %+v)", got, o)
	}
}

func TestUnchangedStatusWakesNoWatcher(t *testing.T) {
	s, _ := Open(":memory:")
	defer s.Close()
	s.Create("vpc", "a", "", map[string]string{}, nil)
	u := StatusUpdate{Phase: PhaseActive, Status: map[string]int{"n": 1}, ObservedGeneration: 1}
	if err := s.UpdateStatus("vpc", "a", u); err != nil {
		t.Fatal(err)
	}
	before, _ := s.Get("vpc", "a")
	changed := s.Changed()
	if err := s.UpdateStatus("vpc", "a", u); err != nil {
		t.Fatal(err)
	}
	select {
	case <-changed:
		t.Error("an unchanged status woke watchers")
	default:
	}
	if after, _ := s.Get("vpc", "a"); !after.UpdatedAt.Equal(before.UpdatedAt) {
		t.Error("an unchanged status was written")
	}
	u.Message = "boom"
	s.UpdateStatus("vpc", "a", u)
	select {
	case <-changed:
	default:
		t.Error("a changed status woke no watcher")
	}
	if err := s.UpdateStatus("vpc", "missing", u); err == nil {
		t.Error("no error for a missing object")
	}
}

// The database holds passwords in plain text: Open narrows an existing file
// to 0600, and SQLite gives the WAL the same mode.
func TestOpenOwnerOnly(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	if err := os.WriteFile(path, nil, 0o644); err != nil {
		t.Fatal(err)
	}
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	if _, err := s.Create("vpc", "vpc-1", "", vpcSpec{CIDR: "10.0.0.0/16"}, nil); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{path, path + "-wal"} {
		if fi, err := os.Stat(f); err != nil || fi.Mode().Perm() != 0o600 {
			t.Errorf("%s: mode %v, %v", f, fi.Mode().Perm(), err)
		}
	}
}
