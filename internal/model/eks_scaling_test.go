package model

import (
	"slices"
	"testing"
)

func TestNodeIndices(t *testing.T) {
	s := EKSNodegroupSpec{DesiredSize: 4}
	if got := s.NodeIndices(); !slices.Equal(got, []int{0, 1, 2, 3}) {
		t.Fatalf("indices = %v", got)
	}
	// The autoscaler drains node 1.
	if !s.RemoveNode(1) || s.DesiredSize != 3 || !slices.Equal(s.NodeIndices(), []int{0, 2, 3}) {
		t.Fatalf("after removing 1: %+v %v", s, s.NodeIndices())
	}
	if s.RemoveNode(1) {
		t.Error("removed a node twice")
	}
	// Growing fills the hole first.
	s.Resize(4)
	if !slices.Equal(s.NodeIndices(), []int{0, 1, 2, 3}) || len(s.Skip) != 0 {
		t.Errorf("after growing: %+v %v", s, s.NodeIndices())
	}
	// Removing the last node leaves no hole.
	s.RemoveNode(3)
	if len(s.Skip) != 0 || !slices.Equal(s.NodeIndices(), []int{0, 1, 2}) {
		t.Errorf("after removing the last: %+v", s)
	}
	// Shrinking past a hole forgets it.
	s.RemoveNode(0)
	s.Resize(1)
	if !slices.Equal(s.NodeIndices(), []int{1}) || len(s.Skip) != 1 {
		t.Errorf("after shrinking: %+v %v", s, s.NodeIndices())
	}
	s.Resize(0)
	if len(s.Skip) != 0 || len(s.NodeIndices()) != 0 {
		t.Errorf("empty: %+v", s)
	}
}

func TestNodeIndex(t *testing.T) {
	for name, want := range map[string]int{
		"cc-dev-game-0":   0,
		"cc-dev-game-12":  12,
		"cc-dev-game-01":  -1, // not a name the group gives
		"cc-dev-game--1":  -1,
		"cc-dev-games-0":  -1,
		"cc-dev-game-0-x": -1,
		"cc-dev-system-0": -1,
	} {
		if got := NodeIndex("cc", "dev", "game", name); got != want {
			t.Errorf("NodeIndex(%s) = %d, want %d", name, got, want)
		}
	}
}
