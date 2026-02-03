package runtime

import (
	"fmt"
	"testing"
)

func TestAllocateUnique(t *testing.T) {
	pa := NewPortAllocator(30000, 30099)
	seen := make(map[int]bool)

	for i := 0; i < 50; i++ {
		port, err := pa.Allocate(fmt.Sprintf("test-%d", i))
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

	p1, err := pa.Allocate("svc-a")
	if err != nil {
		t.Fatal(err)
	}
	p2, err := pa.Allocate("svc-b")
	if err != nil {
		t.Fatal(err)
	}
	p3, err := pa.Allocate("svc-c")
	if err != nil {
		t.Fatal(err)
	}

	// Pool should be exhausted
	_, err = pa.Allocate("svc-d")
	if err == nil {
		t.Fatal("expected error when pool exhausted")
	}

	// Release one and reallocate with a new name
	pa.Release(p2)
	p4, err := pa.Allocate("svc-e")
	if err != nil {
		t.Fatalf("expected reallocation after release: %v", err)
	}
	// Just verify we got a valid port that's not p1 or p3
	if p4 == p1 || p4 == p3 {
		t.Fatalf("got already-allocated port %d", p4)
	}
}

func TestExhaustPool(t *testing.T) {
	pa := NewPortAllocator(30000, 30004)

	for i := 0; i < 5; i++ {
		_, err := pa.Allocate(fmt.Sprintf("svc-%d", i))
		if err != nil {
			t.Fatalf("allocation %d failed: %v", i, err)
		}
	}

	_, err := pa.Allocate("svc-extra")
	if err == nil {
		t.Fatal("expected error when pool exhausted")
	}
}

func TestPortsInRange(t *testing.T) {
	pa := NewPortAllocator(30000, 30009)

	for i := 0; i < 10; i++ {
		port, err := pa.Allocate(fmt.Sprintf("svc-%d", i))
		if err != nil {
			t.Fatalf("allocation %d failed: %v", i, err)
		}
		if port < 30000 || port > 30009 {
			t.Fatalf("port %d out of range", port)
		}
	}
}

func TestDeterministicAllocation(t *testing.T) {
	// Same name should get same port across different allocator instances
	pa1 := NewPortAllocator(30000, 30099)
	pa2 := NewPortAllocator(30000, 30099)

	port1, err := pa1.Allocate("my-service")
	if err != nil {
		t.Fatal(err)
	}
	port2, err := pa2.Allocate("my-service")
	if err != nil {
		t.Fatal(err)
	}

	if port1 != port2 {
		t.Fatalf("expected deterministic allocation: got %d and %d", port1, port2)
	}
}
