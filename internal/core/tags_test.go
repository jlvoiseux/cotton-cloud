package core

import (
	"testing"
)

func TestSetAndGetTags(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "p1", map[string]any{"Name": "p1"})

	err := s.SetTags(r.URN, map[string]string{"env": "prod", "team": "infra"})
	if err != nil {
		t.Fatalf("SetTags() error: %v", err)
	}

	tags, err := s.GetTags(r.URN)
	if err != nil {
		t.Fatalf("GetTags() error: %v", err)
	}
	if tags["env"] != "prod" {
		t.Errorf("tag env = %q, want %q", tags["env"], "prod")
	}
	if tags["team"] != "infra" {
		t.Errorf("tag team = %q, want %q", tags["team"], "infra")
	}
}

func TestDeleteTags(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "p1", map[string]any{"Name": "p1"})
	s.SetTags(r.URN, map[string]string{"env": "prod", "team": "infra", "version": "1"})

	err := s.DeleteTags(r.URN, []string{"team"})
	if err != nil {
		t.Fatalf("DeleteTags() error: %v", err)
	}

	tags, _ := s.GetTags(r.URN)
	if _, ok := tags["team"]; ok {
		t.Error("tag 'team' should have been deleted")
	}
	if tags["env"] != "prod" {
		t.Error("tag 'env' should still exist")
	}
	if tags["version"] != "1" {
		t.Error("tag 'version' should still exist")
	}
}

func TestFilterByTag(t *testing.T) {
	s := newTestStore()
	r1, _ := s.Create("parent", "a", map[string]any{"Name": "a"})
	r2, _ := s.Create("parent", "b", map[string]any{"Name": "b"})
	s.SetTags(r1.URN, map[string]string{"env": "prod"})
	s.SetTags(r2.URN, map[string]string{"env": "staging"})

	results := s.FilterByTag("parent", "env", "prod")
	if len(results) != 1 {
		t.Fatalf("expected 1 result, got %d", len(results))
	}
	if results[0].URN != r1.URN {
		t.Errorf("expected %q, got %q", r1.URN, results[0].URN)
	}
}

func TestTagsSurviveUpdate(t *testing.T) {
	s := newTestStore()
	r, _ := s.Create("parent", "p1", map[string]any{"Name": "before"})
	s.SetTags(r.URN, map[string]string{"env": "prod"})

	s.Update(r.URN, map[string]any{"Name": "after"})

	tags, _ := s.GetTags(r.URN)
	if tags["env"] != "prod" {
		t.Error("tags should survive Update")
	}
}

func TestTagsOnNonexistentResource(t *testing.T) {
	s := newTestStore()
	err := s.SetTags("urn:cotton:parent/par-nope", map[string]string{"k": "v"})
	if err == nil {
		t.Fatal("SetTags on nonexistent should fail")
	}
	_, err = s.GetTags("urn:cotton:parent/par-nope")
	if err == nil {
		t.Fatal("GetTags on nonexistent should fail")
	}
	err = s.DeleteTags("urn:cotton:parent/par-nope", []string{"k"})
	if err == nil {
		t.Fatal("DeleteTags on nonexistent should fail")
	}
}
