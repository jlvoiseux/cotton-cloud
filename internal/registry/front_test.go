package registry_test

import (
	"errors"
	"net/http/httptest"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/registry"
	"github.com/jlvoiseux/cotton-cloud/internal/registry/registrytest"
)

func TestCheckPush(t *testing.T) {
	fake := registrytest.NewFake()
	fake.Push("cos/api", "v1", "sha256:a")
	fake.Push("scratch", "v1", "sha256:a")
	srv := httptest.NewServer(fake)
	defer srv.Close()
	check := registry.New(func() string { return srv.URL }).CheckPush(func(repo string) (bool, error) {
		if repo == "broken" {
			return false, errors.New("store")
		}
		return repo == "cos/api", nil
	})
	for path, want := range map[string]int{
		"/v2/cos/api/manifests/v1": 403, // immutable, exists
		"/v2/cos/api/manifests/v2": 204, // new tag
		"/v2/scratch/manifests/v1": 204, // mutable
		"/v2/broken/manifests/v1":  500, // refused, not let through
		"/v2/cos/api/blobs/x":      404,
	} {
		rec := httptest.NewRecorder()
		check(rec, httptest.NewRequest("GET", registry.CheckPath+path, nil))
		if rec.Code != want {
			t.Errorf("%s = %d, want %d", path, rec.Code, want)
		}
	}
}
