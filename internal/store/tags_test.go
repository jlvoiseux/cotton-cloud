package store

import "testing"

func TestUpdateTags(t *testing.T) {
	s, _ := Open(":memory:")
	defer s.Close()
	s.Create("k", "a", "", struct{}{}, map[string]string{"x": "1", "y": "2"})
	tags, err := s.UpdateTags("k", "a", map[string]string{"z": "3", "x": "0"}, []string{"y"})
	if err != nil || len(tags) != 2 || tags["x"] != "0" || tags["z"] != "3" {
		t.Fatalf("tags %v, %v", tags, err)
	}
	if o, _ := s.Get("k", "a"); len(o.Tags) != 2 || o.Tags["z"] != "3" {
		t.Errorf("stored %v", o.Tags)
	}
	if _, err := s.UpdateTags("k", "missing", nil, nil); err == nil {
		t.Error("missing object tagged")
	}
}
