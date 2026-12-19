package store

import (
	"errors"
	"sync"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
)

type counterSpec struct {
	N int `json:"n"`
}

func TestUpdateSpecIfConflict(t *testing.T) {
	s, _ := openTemp(t)
	o, err := s.Create("ng", "c/a", "", counterSpec{}, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Another writer gets there first.
	if err := s.UpdateSpec("ng", "c/a", counterSpec{N: 5}); err != nil {
		t.Fatal(err)
	}
	ok, err := s.UpdateSpecIf("ng", "c/a", o.Generation, counterSpec{N: 1})
	if err != nil || ok {
		t.Fatalf("stale write = %v, %v; want refused", ok, err)
	}
	got, _ := s.Get("ng", "c/a")
	var spec counterSpec
	got.DecodeSpec(&spec)
	if spec.N != 5 || got.Generation != 2 {
		t.Errorf("after refused write: %+v gen %d", spec, got.Generation)
	}
	if ok, err := s.UpdateSpecIf("ng", "c/a", got.Generation, counterSpec{N: 6}); err != nil || !ok {
		t.Fatalf("fresh write = %v, %v", ok, err)
	}
	var nf *apierr.NotFoundError
	if _, err := s.UpdateSpecIf("ng", "missing", 1, counterSpec{}); !errors.As(err, &nf) {
		t.Errorf("missing object: %v", err)
	}
}

func TestMutateSpecLosesNoUpdate(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.Create("ng", "c/a", "", counterSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	const writers = 8
	var wg sync.WaitGroup
	for range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := MutateSpec(s, "ng", "c/a", func(_ *Object, spec *counterSpec) error {
				spec.N++
				return nil
			})
			if err != nil {
				t.Error(err)
			}
		}()
	}
	wg.Wait()
	o, _ := s.Get("ng", "c/a")
	var spec counterSpec
	o.DecodeSpec(&spec)
	if spec.N != writers || o.Generation != writers+1 {
		t.Errorf("n = %d, generation %d; want %d, %d", spec.N, o.Generation, writers, writers+1)
	}
}

func TestMutateSpecUnchangedAndErrors(t *testing.T) {
	s, _ := openTemp(t)
	if _, err := s.Create("ng", "c/a", "", counterSpec{N: 1}, nil); err != nil {
		t.Fatal(err)
	}
	if err := MutateSpec(s, "ng", "c/a", func(_ *Object, spec *counterSpec) error { return nil }); err != nil {
		t.Fatal(err)
	}
	if o, _ := s.Get("ng", "c/a"); o.Generation != 1 {
		t.Errorf("unchanged spec bumped the generation to %d", o.Generation)
	}
	boom := errors.New("boom")
	if err := MutateSpec(s, "ng", "c/a", func(_ *Object, spec *counterSpec) error { spec.N = 9; return boom }); err != boom {
		t.Errorf("error = %v", err)
	}
	if o, _ := s.Get("ng", "c/a"); o.Generation != 1 {
		t.Errorf("failed mutation was written")
	}
}
