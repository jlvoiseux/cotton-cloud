package store

import (
	"testing"
	"time"
)

func TestEvents(t *testing.T) {
	s, _ := Open(":memory:")
	defer s.Close()
	s.Create("vpc", "a", "", map[string]string{}, nil)
	s.Record("vpc", "a", EventWarning, "ReconcileError", "boom")
	s.Record("vpc", "a", EventWarning, "ReconcileError", "boom")
	s.Record("vpc", "a", EventWarning, "ReconcileError", "other")
	s.MarkDeleting("vpc", "a")
	s.Remove("vpc", "a")
	s.Create("vpc", "b", "", map[string]string{}, nil)

	all, err := s.Events(EventFilter{})
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range all {
		got = append(got, e.ID+":"+e.Reason)
	}
	want := []string{"b:Created", "a:Deleted", "a:DeleteRequested", "a:ReconcileError", "a:ReconcileError", "a:Created"}
	if len(got) != len(want) {
		t.Fatalf("events = %v", got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("events = %v, want %v", got, want)
		}
	}
	if all[4].Count != 2 || all[4].Message != "boom" || all[3].Count != 1 {
		t.Errorf("repeat not counted: %+v / %+v", all[4], all[3])
	}

	warnings, _ := s.Events(EventFilter{Kind: "vpc", ID: "a", Type: EventWarning})
	if len(warnings) != 2 {
		t.Errorf("warnings = %+v", warnings)
	}
}

func TestChanged(t *testing.T) {
	s, _ := Open(":memory:")
	defer s.Close()
	ch := s.Changed()
	select {
	case <-ch:
		t.Fatal("closed before any change")
	default:
	}
	s.Create("vpc", "a", "", map[string]string{}, nil)
	ch2 := s.Changed()
	s.UpdateStatus("vpc", "a", StatusUpdate{Phase: PhaseActive})
	for _, c := range []<-chan struct{}{ch, ch2} {
		select {
		case <-c:
		case <-time.After(time.Second):
			t.Fatal("not notified")
		}
	}
}
