package runtime

import (
	"testing"
)

func TestAllocateUnique(t *testing.T) {
	pa := NewPortAllocator(30000, 30099)
	seen := make(map[int]bool)

	for i := 0; i < 50; i++ {
		port, err := pa.Allocate()
		if err != nil {
			t.Fatalf("allocation %d failed: %v", i, err)
		}
		if port < 30000 || port > 30099 {
			t.Fatalf("port %d out of range [30000, 30099]", port)
		}
		if seen[port] {
			t.Fatalf("duplicate port %d on allocation %d", port, i)
		}
		seen[port] = true
	}
}

func TestAllocateAndRelease(t *testing.T) {
	pa := NewPortAllocator(30000, 30002)

	p1, err := pa.Allocate()
	if err != nil {
		t.Fatal(err)
	}
	p2, err := pa.Allocate()
	if err != nil {
		t.Fatal(err)
	}
	p3, err := pa.Allocate()
	if err != nil {
		t.Fatal(err)
	}

	// Pool should be exhausted
	_, err = pa.Allocate()
	if err == nil {
		t.Fatal("expected error when pool exhausted")
	}

	// Release one and reallocate
	pa.Release(p2)
	p4, err := pa.Allocate()
	if err != nil {
		t.Fatalf("expected reallocation after release: %v", err)
	}
	if p4 != p2 {
		// p2 was released, so it should be available. But the allocator wraps
		// around, so we just check it's in range and not p1 or p3
		if p4 == p1 || p4 == p3 {
			t.Fatalf("got already-allocated port %d", p4)
		}
	}
}

func TestExhaustPool(t *testing.T) {
	pa := NewPortAllocator(30000, 30004)

	for i := 0; i < 5; i++ {
		_, err := pa.Allocate()
		if err != nil {
			t.Fatalf("allocation %d failed: %v", i, err)
		}
	}

	_, err := pa.Allocate()
	if err == nil {
		t.Fatal("expected error when pool exhausted")
	}
}

func TestPortsInRange(t *testing.T) {
	pa := NewPortAllocator(30000, 30009)

	for i := 0; i < 10; i++ {
		port, err := pa.Allocate()
		if err != nil {
			t.Fatalf("allocation %d failed: %v", i, err)
		}
		if port < 30000 || port > 30009 {
			t.Fatalf("port %d out of range", port)
		}
	}
}
