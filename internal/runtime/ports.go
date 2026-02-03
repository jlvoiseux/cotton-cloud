package runtime

import (
	"fmt"
	"hash/fnv"
	"net"
	"sync"
)

type PortAllocator struct {
	mu        sync.Mutex
	start     int
	end       int
	allocated map[int]bool
}

func NewPortAllocator(start, end int) *PortAllocator {
	return &PortAllocator{
		start:     start,
		end:       end,
		allocated: make(map[int]bool),
	}
}

// Allocate assigns a port deterministically based on the given name,
// ensuring consistent port assignment across runs regardless of creation order.
func (pa *PortAllocator) Allocate(name string) (int, error) {
	pa.mu.Lock()
	defer pa.mu.Unlock()

	poolSize := pa.end - pa.start + 1

	// Hash the name to get a deterministic starting offset
	h := fnv.New32a()
	h.Write([]byte(name))
	offset := int(h.Sum32()) % poolSize
	preferredPort := pa.start + offset

	// Try preferred port first
	if !pa.allocated[preferredPort] && !portInUse(preferredPort) {
		pa.allocated[preferredPort] = true
		return preferredPort, nil
	}

	// Fall back to sequential search from preferred port
	for i := 1; i < poolSize; i++ {
		port := pa.start + (offset+i)%poolSize
		if pa.allocated[port] {
			continue
		}
		if portInUse(port) {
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
