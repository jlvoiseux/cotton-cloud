package runtime

import (
	"fmt"
	"net"
	"sync"
)

type PortAllocator struct {
	mu        sync.Mutex
	start     int
	end       int
	next      int
	allocated map[int]bool
}

func NewPortAllocator(start, end int) *PortAllocator {
	return &PortAllocator{
		start:     start,
		end:       end,
		next:      start,
		allocated: make(map[int]bool),
	}
}

// Allocate assigns the next available port from the pool.
func (pa *PortAllocator) Allocate() (int, error) {
	pa.mu.Lock()
	defer pa.mu.Unlock()

	poolSize := pa.end - pa.start + 1

	for i := 0; i < poolSize; i++ {
		port := pa.next
		pa.next++
		if pa.next > pa.end {
			pa.next = pa.start
		}
		if pa.allocated[port] || portInUse(port) {
			continue
		}
		pa.allocated[port] = true
		return port, nil
	}

	return 0, fmt.Errorf("port pool exhausted (%d-%d)", pa.start, pa.end)
}

func (pa *PortAllocator) Release(port int) {
	pa.mu.Lock()
	defer pa.mu.Unlock()
	delete(pa.allocated, port)
}

func portInUse(port int) bool {
	ln, err := net.Listen("tcp", fmt.Sprintf(":%d", port))
	if err != nil {
		return true
	}
	ln.Close()
	return false
}
