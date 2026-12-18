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
	closed     bool
}

func newQueue() *queue {
	q := &queue{
		queued:     map[store.Key]bool{},
		processing: map[store.Key]bool{},
		dirty:      map[store.Key]bool{},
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
	time.AfterFunc(d, func() { q.add(k) })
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
	q.cond.Broadcast()
}
