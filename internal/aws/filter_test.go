package aws

import "testing"

func TestMatch(t *testing.T) {
	fields := map[string][]string{"vpc-id": {"vpc-1"}, "state": {"available"}}
	tags := map[string]string{"Name": "dev-private-a", "tier": "private"}
	cases := []struct {
		filters []Filter
		want    bool
	}{
		{nil, true},
		{[]Filter{{"vpc-id", []string{"vpc-1"}}}, true},
		{[]Filter{{"vpc-id", []string{"vpc-2", "vpc-1"}}}, true},
		{[]Filter{{"vpc-id", []string{"vpc-2"}}}, false},
		{[]Filter{{"vpc-id", []string{"vpc-1"}}, {"state", []string{"pending"}}}, false},
		{[]Filter{{"tag:tier", []string{"private"}}}, true},
		{[]Filter{{"tag:Name", []string{"dev-*"}}}, true},
		{[]Filter{{"tag:Name", []string{"prod-*"}}}, false},
		{[]Filter{{"tag:missing", []string{"x"}}}, false},
		{[]Filter{{"tag-key", []string{"tier"}}}, true},
	}
	for i, c := range cases {
		got, err := Match(c.filters, fields, tags)
		if err != nil || got != c.want {
			t.Errorf("case %d: got %v, %v; want %v", i, got, err, c.want)
		}
	}
}

func TestUnsupportedFilterFailsLoudly(t *testing.T) {
	if _, err := Match([]Filter{{"owner-id", []string{"1"}}}, map[string][]string{}, nil); err == nil {
		t.Error("unsupported filter accepted")
	}
}

func TestIDs(t *testing.T) {
	if id := NewID("vpc"); len(id) != len("vpc-0")+16 {
		t.Errorf("NewID = %q", id)
	}
	if id := NewUniqueID("AROA"); len(id) != 21 {
		t.Errorf("NewUniqueID = %q", id)
	}
}
