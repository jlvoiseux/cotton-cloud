package reconcile

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

type fakeReconciler struct {
	mu          sync.Mutex
	reconciled  map[string]int
	finalized   map[string]int
	failFirst   int // fail this many passes per object before succeeding
	pendingFor  int // report pending this many passes before active
	concurrent  atomic.Int32
	maxParallel atomic.Int32
	delay       time.Duration
}

func newFake() *fakeReconciler {
	return &fakeReconciler{reconciled: map[string]int{}, finalized: map[string]int{}}
}

func (f *fakeReconciler) Reconcile(ctx context.Context, o *store.Object) (Outcome, error) {
	n := f.concurrent.Add(1)
	defer f.concurrent.Add(-1)
	for {
		m := f.maxParallel.Load()
		if n <= m || f.maxParallel.CompareAndSwap(m, n) {
			break
		}
	}
	time.Sleep(f.delay)
	f.mu.Lock()
	f.reconciled[o.ID]++
	pass := f.reconciled[o.ID]
	f.mu.Unlock()
	if pass <= f.failFirst {
		return Outcome{}, errors.New("transient")
	}
	if pass <= f.failFirst+f.pendingFor {
		return Outcome{Phase: store.PhasePending, RequeueAfter: 5 * time.Millisecond}, nil
	}
	return Outcome{Status: map[string]int{"pass": pass}}, nil
}

func (f *fakeReconciler) Finalize(ctx context.Context, o *store.Object) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.finalized[o.ID]++
	return nil
}

func (f *fakeReconciler) count(id string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.reconciled[id]
}

func setup(t *testing.T, path string) (*store.Store, *Manager, *fakeReconciler, context.CancelFunc) {
	t.Helper()
	if path == "" {
		path = filepath.Join(t.TempDir(), "state.db")
	}
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	m := NewManager(s, Options{Workers: 4, Resync: time.Hour, BackoffBase: time.Millisecond, BackoffLimit: 10 * time.Millisecond})
	f := newFake()
	m.Register("thing", f)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { m.Run(ctx); close(done) }()
	stop := func() { cancel(); <-done; s.Close() }
	t.Cleanup(func() {
		select {
		case <-done:
		default:
			stop()
		}
	})
	return s, m, f, stop
}

func waitFor(t *testing.T, what string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", what)
}

func phaseIs(s *store.Store, id, phase string) func() bool {
	return func() bool {
		o, err := s.Get("thing", id)
		return err == nil && o.Phase == phase
	}
}

func TestCreatedObjectBecomesActive(t *testing.T) {
	s, _, _, _ := setup(t, "")
	s.Create("thing", "a", "", map[string]string{"v": "1"}, nil)
	waitFor(t, "active", phaseIs(s, "a", store.PhaseActive))
	o, _ := s.Get("thing", "a")
	if o.ObservedGeneration != 1 || o.Message != "" {
		t.Errorf("observed %d message %q", o.ObservedGeneration, o.Message)
	}
}

func TestFailuresAreRetried(t *testing.T) {
	s, _, f, _ := setup(t, "")
	f.failFirst = 3
	s.Create("thing", "a", "", nil, nil)
	waitFor(t, "active after retries", phaseIs(s, "a", store.PhaseActive))
	// At least: the resync at start may add a pass of its own.
	if n := f.count("a"); n < 4 {
		t.Errorf("passes = %d, want 3 failures and a success", n)
	}
}

func TestPendingIsPolled(t *testing.T) {
	s, _, f, _ := setup(t, "")
	f.pendingFor = 2
	s.Create("thing", "a", "", nil, nil)
	waitFor(t, "active after polling", phaseIs(s, "a", store.PhaseActive))
}

func TestSpecUpdateIsReconciled(t *testing.T) {
	s, _, _, _ := setup(t, "")
	s.Create("thing", "a", "", map[string]string{"v": "1"}, nil)
	waitFor(t, "active", phaseIs(s, "a", store.PhaseActive))
	s.UpdateSpec("thing", "a", map[string]string{"v": "2"})
	waitFor(t, "generation 2 observed", func() bool {
		o, _ := s.Get("thing", "a")
		return o.ObservedGeneration == 2
	})
}

func TestDeleteFinalizesAndRemoves(t *testing.T) {
	s, _, f, _ := setup(t, "")
	s.Create("thing", "a", "", nil, nil)
	waitFor(t, "active", phaseIs(s, "a", store.PhaseActive))
	s.MarkDeleting("thing", "a")
	waitFor(t, "removed", func() bool { _, err := s.Get("thing", "a"); return err != nil })
	if f.finalized["a"] != 1 {
		t.Errorf("finalized %d times, want 1", f.finalized["a"])
	}
}

func TestRestartPicksUpExistingObjects(t *testing.T) {
	path := filepath.Join(t.TempDir(), "state.db")
	s, err := store.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Written while no manager was running, as if Cotton Cloud died mid-apply.
	s.Create("thing", "a", "", nil, nil)
	s.Close()

	s2, _, f, _ := setup(t, path)
	waitFor(t, "active after restart", phaseIs(s2, "a", store.PhaseActive))
	if f.count("a") == 0 {
		t.Error("never reconciled")
	}
}

func TestSameKeyIsNeverProcessedConcurrently(t *testing.T) {
	s, m, f, _ := setup(t, "")
	f.delay = 5 * time.Millisecond
	s.Create("thing", "a", "", nil, nil)
	for i := 0; i < 50; i++ {
		m.enqueue(store.Key{Kind: "thing", ID: "a"})
	}
	waitFor(t, "active", phaseIs(s, "a", store.PhaseActive))
	time.Sleep(30 * time.Millisecond)
	if p := f.maxParallel.Load(); p > 1 {
		t.Errorf("max parallel passes for one key = %d, want 1", p)
	}
}

func TestKindsWithoutReconcilerAreIgnored(t *testing.T) {
	s, _, _, _ := setup(t, "")
	s.Create("record", "r", "", nil, nil)
	time.Sleep(20 * time.Millisecond)
	if o, _ := s.Get("record", "r"); o.Phase != store.PhasePending {
		t.Errorf("record phase = %q, want untouched", o.Phase)
	}
}

// A key requeued with a delay while a delayed add is pending gets one
// pass, not one per requeue: resyncs of an object that stays pending must
// not pile up chains of passes.
func TestDelayedAddsOfAKeyCollapse(t *testing.T) {
	q := newQueue()
	defer q.close()
	k := store.Key{Kind: "thing", ID: "a"}
	for range 10 {
		q.addAfter(k, 20*time.Millisecond)
	}
	q.addAfter(k, 10*time.Millisecond) // an earlier one replaces it
	k2, _ := q.get()
	if k2 != k {
		t.Fatalf("got %v", k2)
	}
	q.done(k)
	time.Sleep(50 * time.Millisecond)
	q.mu.Lock()
	n := len(q.items)
	q.mu.Unlock()
	if n != 0 {
		t.Errorf("%d more passes queued", n)
	}
}
