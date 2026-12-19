// Package registrytest is an in-memory OCI registry for tests.
package registrytest

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"
)

// Fake is an in-memory OCI registry: Push tags a manifest; the tag list,
// manifest GET and DELETE, and config blob GET endpoints are served.
type Fake struct {
	mu sync.Mutex
	// repos maps repository to tag to digest.
	repos map[string]map[string]string
	// Created is the config's creation time of a digest; none by default.
	Created map[string]time.Time
}

func NewFake() *Fake {
	return &Fake{repos: map[string]map[string]string{}, Created: map[string]time.Time{}}
}

func (f *Fake) Push(repo, tag, digest string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.repos[repo] == nil {
		f.repos[repo] = map[string]string{}
	}
	f.repos[repo][tag] = digest
}

func (f *Fake) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	f.mu.Lock()
	defer f.mu.Unlock()
	path := strings.TrimPrefix(r.URL.Path, "/v2/")
	if repo, ok := strings.CutSuffix(path, "/tags/list"); ok {
		tags, ok := f.repos[repo]
		if !ok {
			http.Error(w, `{"errors":[{"code":"NAME_UNKNOWN"}]}`, http.StatusNotFound)
			return
		}
		list := []string{}
		for t := range tags {
			list = append(list, t)
		}
		json.NewEncoder(w).Encode(map[string]any{"name": repo, "tags": list})
		return
	}
	if i := strings.LastIndex(path, "/blobs/config-"); i >= 0 {
		created := f.Created[path[i+len("/blobs/config-"):]]
		if created.IsZero() {
			w.Write([]byte(`{}`))
			return
		}
		json.NewEncoder(w).Encode(map[string]any{"created": created})
		return
	}
	i := strings.LastIndex(path, "/manifests/")
	if i < 0 {
		http.NotFound(w, r)
		return
	}
	repo, ref := path[:i], path[i+len("/manifests/"):]
	digest := ""
	for tag, d := range f.repos[repo] {
		if tag == ref || d == ref {
			digest = d
		}
	}
	if digest == "" {
		http.NotFound(w, r)
		return
	}
	switch r.Method {
	case http.MethodGet:
		w.Header().Set("Docker-Content-Digest", digest)
		w.Header().Set("Content-Type", "application/vnd.oci.image.manifest.v1+json")
		w.Write([]byte(`{"config":{"size":100,"digest":"config-` + digest + `"},"layers":[{"size":1000},{"size":24}]}`))
	case http.MethodDelete:
		for tag, d := range f.repos[repo] {
			if d == digest {
				delete(f.repos[repo], tag)
			}
		}
		w.WriteHeader(http.StatusAccepted)
	}
}

// Tags returns a repository's tags.
func (f *Fake) Tags(repo string) []string {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []string
	for t := range f.repos[repo] {
		out = append(out, t)
	}
	return out
}
