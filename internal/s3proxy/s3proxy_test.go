package s3proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/jlvoiseux/cotton-cloud/internal/store"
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
	proxy := httptest.NewServer(New(func() string { return backend.URL }, tags, nil, nil))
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
	proxy := httptest.NewServer(New(func() string { return "" }, &memTags{}, nil, nil))
	defer proxy.Close()
	resp, err := http.Get(proxy.URL + "/bucket")
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("status = %d, want 503", resp.StatusCode)
	}
}

func TestVirtualHostedStyle(t *testing.T) {
	var got []string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Method+" "+r.URL.Path)
	}))
	defer backend.Close()
	tags := &memTags{tags: map[string]map[string]string{}}
	proxy := httptest.NewServer(New(func() string { return backend.URL }, tags, nil, nil))
	defer proxy.Close()
	for _, c := range []struct{ host, path string }{
		{"cos-backups.localhost:4567", "/"},
		{"cos-backups.localhost", "/dumps/a.sql"},
		{"localhost:4567", "/other/key"},
	} {
		req, _ := http.NewRequest("PUT", proxy.URL+c.path, nil)
		req.Host = c.host
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
	}
	want := []string{"PUT /cos-backups/", "PUT /cos-backups/dumps/a.sql", "PUT /other/key"}
	for i := range want {
		if i >= len(got) || got[i] != want[i] {
			t.Fatalf("store saw %q, want %q", got, want)
		}
	}
	if _, ok := tags.tags["cos-backups"]; !ok {
		t.Error("virtual-hosted CreateBucket not tracked")
	}
}

// Objects stored compressed reach clients as stored, and a store that
// does not answer is not a missing bucket.
func TestProxyLeavesObjectsAndFailuresAsTheyAre(t *testing.T) {
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Accept-Encoding") != "" {
			t.Errorf("the proxy asked for %s", r.Header.Get("Accept-Encoding"))
		}
		w.Header().Set("Content-Encoding", "gzip")
		w.Write([]byte("stored bytes"))
	}))
	st, _ := store.Open(":memory:")
	defer st.Close()
	proxy := httptest.NewServer(New(func() string { return backend.URL }, &memTags{}, &Configs{Store: st}, nil))
	defer proxy.Close()
	client := &http.Client{Transport: &http.Transport{DisableCompression: true}}
	get := func(path string) (int, string) {
		resp, err := client.Get(proxy.URL + path)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}
	if code, body := get("/bucket/dump.gz"); code != http.StatusOK || body != "stored bytes" {
		t.Errorf("object: %d %q", code, body)
	}
	backend.Close()
	if code, body := get("/a&b?lifecycle"); code != http.StatusServiceUnavailable || !strings.Contains(body, "/a&amp;b") {
		t.Errorf("sub-resource while the store is down: %d %s", code, body)
	}
}
