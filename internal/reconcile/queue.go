package reconcile

import (
	"sync"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// queue is a work queue of object keys. A key is queued at most once, and
// never handed to two workers at the same time: a key added while it is
// being processed is queued again when the worker calls done.
type queue struct {
	mu         sync.Mutex
	cond       *sync.Cond
	items      []store.Key
	queued     map[store.Key]bool
	processing map[store.Key]bool
	dirty      map[store.Key]bool
	// waiting holds one timer per key added with a delay, and when it
	// fires: a key has at most one pending delayed add, or every requeue
	// and resync would start another chain of passes.
	waiting map[store.Key]*delayed
	closed  bool
}

type delayed struct {
	timer *time.Timer
	at    time.Time
}

func newQueue() *queue {
	q := &queue{
		queued:     map[store.Key]bool{},
		processing: map[store.Key]bool{},
		dirty:      map[store.Key]bool{},
		waiting:    map[store.Key]*delayed{},
	}
	q.cond = sync.NewCond(&q.mu)
	return q
}

func (q *queue) add(k store.Key) {
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed || q.queued[k] {
		return
	}
	if q.processing[k] {
		q.dirty[k] = true
		return
	}
	q.queued[k] = true
	q.items = append(q.items, k)
	q.cond.Signal()
}

func (q *queue) addAfter(k store.Key, d time.Duration) {
	if d <= 0 {
		q.add(k)
		return
	}
	at := time.Now().Add(d)
	q.mu.Lock()
	defer q.mu.Unlock()
	if q.closed {
		return
	}
	if w, ok := q.waiting[k]; ok {
		// Keep the earlier of the two.
		if !at.Before(w.at) || !w.timer.Stop() {
			return
		}
	}
	w := &delayed{at: at}
	w.timer = time.AfterFunc(d, func() {
		q.mu.Lock()
		if q.waiting[k] == w {
			delete(q.waiting, k)
		}
		q.mu.Unlock()
		q.add(k)
	})
	q.waiting[k] = w
}

// get blocks until a key is ready or the queue is closed.
func (q *queue) get() (store.Key, bool) {
	q.mu.Lock()
	defer q.mu.Unlock()
	for len(q.items) == 0 && !q.closed {
		q.cond.Wait()
	}
	if q.closed {
		return store.Key{}, false
	}
	k := q.items[0]
	q.items = q.items[1:]
	delete(q.queued, k)
	q.processing[k] = true
	return k, true
}

func (q *queue) done(k store.Key) {
	q.mu.Lock()
	delete(q.processing, k)
	requeue := q.dirty[k]
	delete(q.dirty, k)
	q.mu.Unlock()
	if requeue {
		q.add(k)
	}
}

func (q *queue) close() {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.closed = true
	for _, w := range q.waiting {
		w.timer.Stop()
	}
	q.cond.Broadcast()
}
