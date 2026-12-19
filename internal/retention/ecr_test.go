package retention

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/registry"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

const policy = `{"rules":[
 {"rulePriority":1,"description":"keep 2 releases","selection":{"tagStatus":"tagged","tagPrefixList":["release-"],"countType":"imageCountMoreThan","countNumber":2},"action":{"type":"expire"}},
 {"rulePriority":2,"description":"untagged after a day","selection":{"tagStatus":"untagged","countType":"sinceImagePushed","countUnit":"days","countNumber":1},"action":{"type":"expire"}},
 {"rulePriority":3,"description":"5 of the rest","selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":3},"action":{"type":"expire"}}]}`

func TestEvaluate(t *testing.T) {
	p, err := ParsePolicy(policy)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	at := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	images := []Image{
		{"r1", []string{"release-1"}, at(50)},
		{"r2", []string{"release-2"}, at(40)},
		{"r3", []string{"release-3", "latest"}, at(30)},
		{"u-old", nil, at(30)},
		{"u-new", nil, at(2)},
		{"c1", []string{"ci-1"}, at(10)},
		{"c2", []string{"ci-2"}, at(9)},
		{"c3", []string{"ci-3"}, at(8)},
		{"c4", []string{"ci-4"}, at(7)},
	}
	got := Evaluate(p, images, now)
	want := []string{"c1", "r1", "u-old"}
	if len(got) != len(want) {
		t.Fatalf("expired %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("expired %v, want %v", got, want)
		}
	}
	for _, bad := range []string{
		`{"rules":[]}`,
		`{"rules":[{"rulePriority":1,"selection":{"tagStatus":"tagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		`{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}},{"rulePriority":2,"selection":{"tagStatus":"untagged","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`,
		`{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"sinceImagePushed","countNumber":1},"action":{"type":"expire"}}]}`,
	} {
		if _, err := ParsePolicy(bad); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestECRRun(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(":memory:")
	defer st.Close()
	fake := registry.NewFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	keep2 := `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":2},"action":{"type":"expire"}}]}`
	st.Create(model.KindECRRepository, "game", "", model.ECRRepositorySpec{LifecyclePolicy: keep2}, nil)
	st.Create(model.KindECRRepository, "other", "", model.ECRRepositorySpec{}, nil)

	clock := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	gcs := 0
	e := &ECR{Store: st, Registry: registry.New(func() string { return srv.URL }), Now: func() time.Time { return clock },
		GC: func(context.Context) error { gcs++; return nil }}
	for i, d := range []string{"sha256:a", "sha256:b", "sha256:c"} {
		fake.Push("game", "v"+string(rune('1'+i)), d)
		fake.Push("other", "v"+string(rune('1'+i)), d)
		if _, err := e.Run(ctx); err != nil {
			t.Fatal(err)
		}
		clock = clock.Add(time.Minute)
	}
	if tags := fake.Tags("game"); len(tags) != 2 {
		t.Errorf("game tags %v; want the 2 newest", tags)
	}
	if tags := fake.Tags("other"); len(tags) != 3 {
		t.Errorf("a repository without policy lost images: %v", tags)
	}
	if gcs != 1 {
		t.Errorf("garbage collections: %d", gcs)
	}
	o, _ := st.Get(model.KindECRRepository, "game")
	var status ECRStatus
	o.DecodeStatus(&status)
	if len(status.Images) != 2 || status.Images["sha256:c"].PushedAt.IsZero() {
		t.Errorf("status %+v", status)
	}
}
