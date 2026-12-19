// Package reconcile converges the runtime to the desired state in the store.
//
// The facade only records desired state and returns; a Manager picks up every
// change, calls the Reconciler registered for the object's kind in the
// background, records the outcome as status, and retries with backoff on
// failure. A periodic resync repairs drift (a container deleted by hand, a
// node gone after a Docker restart).
package reconcile

import (
	"context"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/metrics"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// DefaultPoll is the requeue delay reconcilers use while waiting on progress.
const DefaultPoll = 3 * time.Second

// Outcome is what a reconcile pass reports.
type Outcome struct {
	// Phase is store.PhaseActive once converged, or store.PhasePending while
	// still converging (waiting on a dependency, a node still booting).
	// Empty means PhaseActive.
	Phase string
	// Status is the new actual state; nil keeps the current one.
	Status any
	// RequeueAfter schedules another pass, to poll progress.
	RequeueAfter time.Duration
	// Message explains the phase, for one settled on without an error
	// (a PhaseFailed the reconciler gave up on).
	Message string
}

// Reconciler converges one kind of object.
type Reconciler interface {
	// Reconcile makes the runtime match the object's spec. It must be
	// idempotent: it runs again on every resync.
	Reconcile(ctx context.Context, o *store.Object) (Outcome, error)
	// Finalize tears down what Reconcile created. Once it returns nil the
	// object is removed from the store. It must succeed when there is
	// nothing left to remove.
	Finalize(ctx context.Context, o *store.Object) error
}

type Options struct {
	Workers      int           // concurrent passes across all kinds
	Resync       time.Duration // period of the full resync
	PassTimeout  time.Duration // upper bound for one pass
	BackoffBase  time.Duration
	BackoffLimit time.Duration
}

func (o *Options) defaults() {
	if o.Workers == 0 {
		o.Workers = 4
	}
	if o.Resync == 0 {
		o.Resync = 30 * time.Second
	}
	if o.PassTimeout == 0 {
		o.PassTimeout = 10 * time.Minute
	}
	if o.BackoffBase == 0 {
		o.BackoffBase = time.Second
	}
	if o.BackoffLimit == 0 {
		o.BackoffLimit = time.Minute
	}
}

type Manager struct {
	store       *store.Store
	opts        Options
	reconcilers map[string]Reconciler
	queue       *queue

	mu       sync.Mutex
	failures map[store.Key]int

	// OnConverged, if set, is called after an object converges.
	OnConverged func(o *store.Object)
}

func NewManager(s *store.Store, opts Options) *Manager {
	opts.defaults()
	return &Manager{
		store:       s,
		opts:        opts,
		reconcilers: map[string]Reconciler{},
		queue:       newQueue(),
		failures:    map[store.Key]int{},
	}
}

// Register sets the reconciler for a kind. Kinds without one are plain
// records: the facade manages them entirely.
func (m *Manager) Register(kind string, r Reconciler) {
	m.reconcilers[kind] = r
}

// Handles reports whether a kind has a reconciler.
func (m *Manager) Handles(kind string) bool {
	_, ok := m.reconcilers[kind]
	return ok
}

// Run processes changes until ctx is cancelled. Every object is reconciled
// once at start, which is how state is picked up again after a restart.
func (m *Manager) Run(ctx context.Context) {
	m.store.Subscribe(m.enqueue)
	m.Resync()

	var wg sync.WaitGroup
	for i := 0; i < m.opts.Workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				k, ok := m.queue.get()
				if !ok {
					return
				}
				m.process(ctx, k)
				m.queue.done(k)
			}
		}()
	}

	ticker := time.NewTicker(m.opts.Resync)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			m.queue.close()
			wg.Wait()
			return
		case <-ticker.C:
			m.Resync()
		}
	}
}

func (m *Manager) enqueue(k store.Key) {
	if _, ok := m.reconcilers[k.Kind]; ok {
		m.queue.add(k)
	}
}

// Resync queues every object: periodically, at start, and for changes that
// concern many objects at once (an environment stopped or started).
func (m *Manager) Resync() {
	objs, err := m.store.ListAll()
	if err != nil {
		slog.Error("resync: list objects", "error", err)
		return
	}
	for _, o := range objs {
		m.enqueue(o.Key())
	}
}

func (m *Manager) process(ctx context.Context, k store.Key) {
	r := m.reconcilers[k.Kind]
	o, err := m.store.Get(k.Kind, k.ID)
	if err != nil {
		m.forget(k) // removed meanwhile
		return
	}
	if ctx.Err() != nil {
		return
	}
	passCtx, cancel := context.WithTimeout(ctx, m.opts.PassTimeout)
	defer cancel()
	log := slog.With("kind", k.Kind, "id", k.ID)
	start := time.Now()
	result := "error"
	defer func() {
		metrics.ReconcileDuration.WithLabelValues(k.Kind).Observe(time.Since(start).Seconds())
		metrics.ReconcilePasses.WithLabelValues(k.Kind, result).Inc()
	}()

	if o.Deleting {
		if err := r.Finalize(passCtx, o); err != nil {
			log.Warn("finalize failed, retrying", "error", err)
			if o.Message != err.Error() {
				m.store.Record(k.Kind, k.ID, store.EventWarning, "FinalizeError", err.Error())
			}
			m.store.UpdateStatus(k.Kind, k.ID, store.StatusUpdate{Phase: store.PhaseDeleting, Message: err.Error()})
			m.retry(k)
			return
		}
		if err := m.store.Remove(k.Kind, k.ID); err != nil {
			log.Error("remove after finalize", "error", err)
		}
		log.Info("deleted")
		result = "deleted"
		m.forget(k)
		return
	}

	out, err := r.Reconcile(passCtx, o)
	if err != nil {
		// Never converged: still creating, keep trying. Converged once:
		// the object is degraded until a pass succeeds again.
		phase := store.PhaseFailed
		if o.ObservedGeneration == 0 {
			phase = store.PhasePending
		}
		log.Warn("reconcile failed, retrying", "error", err)
		// The same error again is no news.
		if o.Phase != phase || o.Message != err.Error() {
			m.store.Record(k.Kind, k.ID, store.EventWarning, "ReconcileError", err.Error())
		}
		m.store.UpdateStatus(k.Kind, k.ID, store.StatusUpdate{Phase: phase, Status: out.Status, Message: err.Error()})
		m.retry(k)
		return
	}

	phase := out.Phase
	if phase == "" {
		phase = store.PhaseActive
	}
	result = phase
	if phase == store.PhaseStopped && o.Phase != store.PhaseStopped {
		log.Info("stopped")
		m.store.Record(k.Kind, k.ID, store.EventNormal, "Stopped", "its environment is stopped")
	}
	update := store.StatusUpdate{Phase: phase, Status: out.Status, Message: out.Message}
	if phase == store.PhaseStopped {
		// A change made while stopped is recorded and applied on start:
		// the API reports it done rather than keep a client waiting.
		update.ObservedGeneration = o.Generation
	}
	converged := false
	if phase == store.PhaseActive {
		update.ObservedGeneration = o.Generation
		if o.Phase != store.PhaseActive || o.ObservedGeneration != o.Generation {
			log.Info("active")
			m.store.Record(k.Kind, k.ID, store.EventNormal, "Converged", fmt.Sprintf("generation %d", o.Generation))
			converged = true
		}
	}
	if err := m.store.UpdateStatus(k.Kind, k.ID, update); err != nil {
		log.Error("record status", "error", err)
	} else if converged && m.OnConverged != nil {
		m.OnConverged(o)
	}
	m.forget(k)
	if out.RequeueAfter > 0 {
		m.queue.addAfter(k, out.RequeueAfter)
	}
}

func (m *Manager) retry(k store.Key) {
	m.mu.Lock()
	n := m.failures[k]
	m.failures[k] = n + 1
	m.mu.Unlock()
	d := m.opts.BackoffBase << min(n, 16)
	if d > m.opts.BackoffLimit || d <= 0 {
		d = m.opts.BackoffLimit
	}
	m.queue.addAfter(k, d)
}

func (m *Manager) forget(k store.Key) {
	m.mu.Lock()
	delete(m.failures, k)
	m.mu.Unlock()
}
