package retention

import (
	"context"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/registry"
	"github.com/jlvoiseux/cotton-cloud/internal/registry/registrytest"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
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
		{"r1", []string{"release-1"}, at(50), time.Time{}},
		{"r2", []string{"release-2"}, at(40), time.Time{}},
		{"r3", []string{"release-3", "latest"}, at(30), time.Time{}},
		{"u-old", nil, at(30), time.Time{}},
		{"u-new", nil, at(2), time.Time{}},
		{"c1", []string{"ci-1"}, at(10), time.Time{}},
		{"c2", []string{"ci-2"}, at(9), time.Time{}},
		{"c3", []string{"ci-3"}, at(8), time.Time{}},
		{"c4", []string{"ci-4"}, at(7), time.Time{}},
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
	fake := registrytest.NewFake()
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

// Images pushed between two passes tie on their push time: their build
// time, then their tags, decide, the same way every time; one whose
// order is unknown is not expired in the pass that finds it.
func TestEvaluateTies(t *testing.T) {
	p, _ := ParsePolicy(`{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`)
	now := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	seen := now.Add(-time.Hour)
	built := func(h int) time.Time { return now.Add(-time.Duration(h) * time.Hour) }
	images := []Image{
		{"sha256:b", []string{"v1"}, seen, built(5)},
		{"sha256:a", []string{"v2"}, seen, built(3)},
		{"sha256:c", []string{"v3"}, seen, time.Time{}},
	}
	for range 5 {
		if got := Evaluate(p, images, now); len(got) != 2 || got[0] != "sha256:b" || got[1] != "sha256:c" {
			t.Fatalf("expired %v", got)
		}
		images[0], images[2] = images[2], images[0]
	}
	// First seen now, without a build time: kept for this pass.
	fresh := []Image{{"sha256:x", []string{"a"}, now, time.Time{}}, {"sha256:y", []string{"b"}, now, time.Time{}}}
	if got := Evaluate(p, fresh, now); len(got) != 0 {
		t.Errorf("expired %v in the pass that found them", got)
	}
	if got := Evaluate(p, fresh, now.Add(time.Minute)); len(got) != 1 || got[0] != "sha256:x" {
		t.Errorf("next pass expired %v", got)
	}
}

func TestGCBackoff(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(":memory:")
	defer st.Close()
	clock := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	calls, fail := 0, true
	e := &ECR{Store: st, Now: func() time.Time { return clock }, GC: func(context.Context) error {
		calls++
		if fail {
			return context.DeadlineExceeded
		}
		return nil
	}}
	if err := e.collect(ctx, clock); err != nil || calls != 0 {
		t.Fatalf("collected with nothing pending: %d, %v", calls, err)
	}
	MarkGCPending(st)
	if err := e.collect(ctx, clock); err == nil || calls != 1 {
		t.Fatalf("first attempt: %d, %v", calls, err)
	}
	clock = clock.Add(90 * time.Minute) // under the doubled interval
	e.collect(ctx, clock)
	if calls != 1 {
		t.Errorf("retried %d times within the backoff", calls-1)
	}
	clock = clock.Add(time.Hour)
	fail = false
	if err := e.collect(ctx, clock); err != nil || calls != 2 {
		t.Fatalf("after the backoff: %d, %v", calls, err)
	}
	if _, err := st.Get(KindGCPending, "registry"); err == nil {
		t.Error("pending mark kept after a collection")
	}
}

// An index (what docker buildx pushes) expires with the images it holds,
// but for those another image still uses.
func TestECRExpiresIndexes(t *testing.T) {
	ctx := context.Background()
	st, _ := store.Open(":memory:")
	defer st.Close()
	fake := registrytest.NewFake()
	srv := httptest.NewServer(fake)
	defer srv.Close()
	st.Create(model.KindECRRepository, "game", "", model.ECRRepositorySpec{LifecyclePolicy: `{"rules":[
		{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":1},"action":{"type":"expire"}}]}`}, nil)
	clock := time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC)
	fake.Children["sha256:old"] = []string{"sha256:old-arm64", "sha256:shared"}
	fake.Children["sha256:new"] = []string{"sha256:new-arm64", "sha256:shared"}
	fake.Created["sha256:old-arm64"], fake.Created["sha256:new-arm64"] = clock.Add(-2*time.Hour), clock.Add(-time.Hour)
	fake.Push("game", "v9", "sha256:old") // the build time decides, not the tag
	fake.Push("game", "v10", "sha256:new")
	e := &ECR{Store: st, Registry: registry.New(func() string { return srv.URL }), Now: func() time.Time { return clock }}
	expired, err := e.Run(ctx)
	if err != nil || !slices.Equal(expired["game"], []string{"sha256:old"}) {
		t.Fatalf("expired %v, %v", expired, err)
	}
	if want := []string{"sha256:old-arm64", "sha256:old"}; !slices.Equal(fake.Deleted, want) {
		t.Errorf("deleted %v, want %v", fake.Deleted, want)
	}
}
