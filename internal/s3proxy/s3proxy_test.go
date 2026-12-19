package s3proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
)

type memTags struct {
	mu   sync.Mutex
	tags map[string]map[string]string
}

func (m *memTags) SetBucketTags(b string, t map[string]string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.tags[b] = t
	return nil
}

func (m *memTags) DeleteBucketTags(b string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.tags, b)
	return nil
}

func TestProxyPassesThroughAndTracksBucketTags(t *testing.T) {
	var gotBodies []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		gotBodies = append(gotBodies, r.Method+" "+r.URL.RequestURI()+" "+string(b))
		if r.URL.Path == "/missing" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		w.Write([]byte("ok"))
	}))
	defer backend.Close()
	tags := &memTags{tags: map[string]map[string]string{}}
	proxy := httptest.NewServer(New(func() string { return backend.URL }, tags, nil))
	defer proxy.Close()

	do := func(method, path, body string) *http.Response {
		req, _ := http.NewRequest(method, proxy.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		return resp
	}

	do("PUT", "/state", `<CreateBucketConfiguration><Tags><Tag><Key>env</Key><Value>dev</Value></Tag></Tags></CreateBucketConfiguration>`)
	if tags.tags["state"]["env"] != "dev" {
		t.Errorf("tags after CreateBucket = %v", tags.tags)
	}
	if !strings.Contains(gotBodies[0], "<Key>env</Key>") {
		t.Errorf("CreateBucket body not forwarded: %q", gotBodies[0])
	}

	// Objects and sub-resources pass through without touching tags.
	do("PUT", "/state/key.tfstate", "data")
	do("PUT", "/state?versioning", "<VersioningConfiguration/>")
	do("DELETE", "/state/key.tfstate", "")
	if _, ok := tags.tags["state"]; !ok {
		t.Error("object calls dropped the bucket tags")
	}

	// A failed delete keeps the tags; a successful one drops them.
	do("DELETE", "/missing", "")
	do("DELETE", "/state", "")
	if _, ok := tags.tags["state"]; ok {
		t.Error("tags kept after DeleteBucket")
	}
	if len(gotBodies) != 6 {
		t.Errorf("backend saw %d requests, want 6", len(gotBodies))
	}
}

func TestProxyNotReady(t *testing.T) {
	proxy := httptest.NewServer(New(func() string { return "" }, &memTags{}, nil))
	defer proxy.Close()
	resp, err := http.Get(proxy.URL + "/bucket")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
}
