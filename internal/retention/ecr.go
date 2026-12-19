// Package retention applies retention rules: ECR lifecycle policies (with
// the registry's garbage collection) and S3 lifecycle configurations.
package retention

import (
	"context"
	"encoding/json"
	"fmt"
	"log/slog"
	"path"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/registry"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Policy is an ECR lifecycle policy.
type Policy struct {
	Rules []Rule `json:"rules"`
}

type Rule struct {
	RulePriority int    `json:"rulePriority"`
	Description  string `json:"description"`
	Selection    struct {
		TagStatus      string   `json:"tagStatus"`
		TagPrefixList  []string `json:"tagPrefixList"`
		TagPatternList []string `json:"tagPatternList"`
		CountType      string   `json:"countType"`
		CountUnit      string   `json:"countUnit"`
		CountNumber    int      `json:"countNumber"`
	} `json:"selection"`
	Action struct {
		Type string `json:"type"`
	} `json:"action"`
}

// ParsePolicy reads and checks a policy as ECR does.
func ParsePolicy(text string) (Policy, error) {
	var p Policy
	if err := json.Unmarshal([]byte(text), &p); err != nil {
		return p, fmt.Errorf("lifecycle policy is not valid JSON: %w", err)
	}
	if len(p.Rules) == 0 {
		return p, fmt.Errorf("lifecycle policy has no rules")
	}
	seen := map[int]bool{}
	for i, r := range p.Rules {
		s := r.Selection
		switch {
		case r.RulePriority < 1 || seen[r.RulePriority]:
			return p, fmt.Errorf("rule %d: rulePriority must be a unique positive integer", i)
		case s.TagStatus != "tagged" && s.TagStatus != "untagged" && s.TagStatus != "any":
			return p, fmt.Errorf("rule %d: tagStatus must be tagged, untagged or any", r.RulePriority)
		case s.TagStatus == "tagged" && len(s.TagPrefixList) == 0 && len(s.TagPatternList) == 0:
			return p, fmt.Errorf("rule %d: a tagged rule needs tagPrefixList or tagPatternList", r.RulePriority)
		case s.TagStatus != "tagged" && (len(s.TagPrefixList) > 0 || len(s.TagPatternList) > 0):
			return p, fmt.Errorf("rule %d: tag lists are only for tagged rules", r.RulePriority)
		case s.CountType != "imageCountMoreThan" && s.CountType != "sinceImagePushed":
			return p, fmt.Errorf("rule %d: countType must be imageCountMoreThan or sinceImagePushed", r.RulePriority)
		case s.CountType == "sinceImagePushed" && s.CountUnit != "days":
			return p, fmt.Errorf("rule %d: sinceImagePushed needs countUnit days", r.RulePriority)
		case s.CountNumber < 1:
			return p, fmt.Errorf("rule %d: countNumber must be at least 1", r.RulePriority)
		case r.Action.Type != "expire":
			return p, fmt.Errorf("rule %d: the action must be expire", r.RulePriority)
		}
		seen[r.RulePriority] = true
	}
	sort.Slice(p.Rules, func(i, j int) bool { return p.Rules[i].RulePriority < p.Rules[j].RulePriority })
	for i, r := range p.Rules {
		if r.Selection.TagStatus == "any" && i != len(p.Rules)-1 {
			return p, fmt.Errorf("rule %d: a tagStatus any rule must have the highest rulePriority", r.RulePriority)
		}
	}
	return p, nil
}

// Image is an image as lifecycle rules see it.
type Image struct {
	Digest   string
	Tags     []string
	PushedAt time.Time
}

func (r Rule) selects(img Image) bool {
	s := r.Selection
	switch s.TagStatus {
	case "untagged":
		return len(img.Tags) == 0
	case "any":
		return true
	}
	if len(img.Tags) == 0 {
		return false
	}
	// Every prefix, and every pattern, must match one of the tags.
	for _, prefix := range s.TagPrefixList {
		if !anyTag(img.Tags, func(t string) bool { return strings.HasPrefix(t, prefix) }) {
			return false
		}
	}
	for _, pattern := range s.TagPatternList {
		if !anyTag(img.Tags, func(t string) bool { ok, _ := path.Match(pattern, t); return ok }) {
			return false
		}
	}
	return true
}

func anyTag(tags []string, f func(string) bool) bool {
	for _, t := range tags {
		if f(t) {
			return true
		}
	}
	return false
}

// Evaluate returns the digests a policy expires. Each image belongs to the
// first rule, by priority, that selects it, whether that rule expires it
// or keeps it.
func Evaluate(p Policy, images []Image, now time.Time) []string {
	claimed := map[string]bool{}
	var expired []string
	for _, r := range p.Rules {
		var sel []Image
		for _, img := range images {
			if !claimed[img.Digest] && r.selects(img) {
				sel = append(sel, img)
				claimed[img.Digest] = true
			}
		}
		sort.Slice(sel, func(i, j int) bool { return sel[i].PushedAt.After(sel[j].PushedAt) })
		for i, img := range sel {
			switch r.Selection.CountType {
			case "imageCountMoreThan":
				if i >= r.Selection.CountNumber {
					expired = append(expired, img.Digest)
				}
			case "sinceImagePushed":
				if now.Sub(img.PushedAt) > time.Duration(r.Selection.CountNumber)*24*time.Hour {
					expired = append(expired, img.Digest)
				}
			}
		}
	}
	sort.Strings(expired)
	return expired
}

// ECRStatus is what Cotton Cloud knows of a repository's images: the
// registry has no push times, nor a list of untagged manifests, so they
// are recorded when an image is first seen.
type ECRStatus struct {
	Images map[string]ECRImage `json:"images"` // by digest
	// LastEvaluatedAt is when the lifecycle policy last ran.
	LastEvaluatedAt time.Time `json:"lastEvaluatedAt,omitzero"`
}

type ECRImage struct {
	Tags     []string  `json:"tags"`
	PushedAt time.Time `json:"pushedAt"`
	Size     int64     `json:"size"`
}

// ECR applies lifecycle policies and collects the registry's garbage.
type ECR struct {
	Store    *store.Store
	Registry *registry.Client
	// GC runs the registry's garbage collection; nil skips it.
	GC func(ctx context.Context) error
	// GCInterval bounds how often GC runs (default 1 hour): it stops the
	// registry for a few seconds.
	GCInterval time.Duration
	Now        func() time.Time

	lastGC    time.Time
	gcPending bool
}

// Run applies every repository's policy once. It returns the digests
// expired, by repository.
func (e *ECR) Run(ctx context.Context) (map[string][]string, error) {
	now := time.Now()
	if e.Now != nil {
		now = e.Now()
	}
	repos, err := e.Store.List(model.KindECRRepository)
	if err != nil {
		return nil, err
	}
	out := map[string][]string{}
	for _, repo := range repos {
		expired, err := e.repository(ctx, repo, now)
		if err != nil {
			if err == registry.ErrUnavailable {
				return out, nil
			}
			slog.Warn("ecr lifecycle", "repository", repo.ID, "error", err)
			continue
		}
		if len(expired) > 0 {
			out[repo.ID] = expired
			e.gcPending = true
		}
	}
	interval := e.GCInterval
	if interval == 0 {
		interval = time.Hour
	}
	if e.gcPending && e.GC != nil && now.Sub(e.lastGC) >= interval {
		if err := e.GC(ctx); err != nil {
			return out, fmt.Errorf("registry garbage collection: %w", err)
		}
		e.lastGC, e.gcPending = now, false
	}
	return out, nil
}

func (e *ECR) repository(ctx context.Context, repo *store.Object, now time.Time) ([]string, error) {
	var status ECRStatus
	repo.DecodeStatus(&status)
	if status.Images == nil {
		status.Images = map[string]ECRImage{}
	}
	tagged, err := e.Registry.Images(ctx, repo.ID)
	if err != nil {
		return nil, err
	}
	current := map[string]ECRImage{}
	for _, img := range tagged {
		c := current[img.Digest]
		c.Tags = append(c.Tags, img.Tag)
		c.Size = img.Size
		current[img.Digest] = c
	}
	// Digests seen before and no longer tagged are untagged images, if the
	// registry still has them.
	for d := range status.Images {
		if _, ok := current[d]; ok {
			continue
		}
		img, err := e.Registry.Image(ctx, repo.ID, d)
		if err != nil {
			return nil, err
		}
		if img != nil {
			current[d] = ECRImage{Size: img.Size}
		}
	}
	for d, img := range current {
		img.PushedAt = now
		if prev, ok := status.Images[d]; ok {
			img.PushedAt = prev.PushedAt
		}
		sort.Strings(img.Tags)
		current[d] = img
	}
	status.Images = current

	var spec model.ECRRepositorySpec
	repo.DecodeSpec(&spec)
	var expired []string
	if spec.LifecyclePolicy != "" {
		p, err := ParsePolicy(spec.LifecyclePolicy)
		if err != nil {
			return nil, err
		}
		var images []Image
		for d, img := range current {
			images = append(images, Image{Digest: d, Tags: img.Tags, PushedAt: img.PushedAt})
		}
		for _, d := range Evaluate(p, images, now) {
			if err := e.Registry.Delete(ctx, repo.ID, d); err != nil {
				return nil, err
			}
			delete(status.Images, d)
			expired = append(expired, d)
		}
		status.LastEvaluatedAt = now
		if len(expired) > 0 {
			e.Store.Record(repo.Kind, repo.ID, store.EventNormal, "ImagesExpired",
				fmt.Sprintf("lifecycle policy expired %d image(s)", len(expired)))
		}
	}
	return expired, e.Store.UpdateStatus(repo.Kind, repo.ID, store.StatusUpdate{Phase: store.PhaseActive, Status: status})
}
