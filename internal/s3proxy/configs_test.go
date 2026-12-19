package s3proxy

import (
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func TestBucketConfigs(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	backendCalls := 0
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		backendCalls++
		if r.URL.Path == "/nope" {
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer backend.Close()
	configs := &Configs{Store: st}
	proxy := httptest.NewServer(New(func() string { return backend.URL }, &memTags{tags: map[string]map[string]string{}}, configs, nil))
	defer proxy.Close()
	do := func(method, path, body string) (int, string) {
		req, _ := http.NewRequest(method, proxy.URL+path, strings.NewReader(body))
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		return resp.StatusCode, string(b)
	}

	if code, body := do("GET", "/b?lifecycle", ""); code != 404 || !strings.Contains(body, "NoSuchLifecycleConfiguration") {
		t.Errorf("missing lifecycle: %d %s", code, body)
	}
	if code, body := do("GET", "/b?encryption", ""); code != 200 || !strings.Contains(body, "AES256") {
		t.Errorf("default encryption: %d %s", code, body)
	}
	if code, body := do("GET", "/nope?policy", ""); code != 404 || !strings.Contains(body, "NoSuchBucket") {
		t.Errorf("missing bucket: %d %s", code, body)
	}
	if code, _ := do("PUT", "/b?lifecycle", "<LifecycleConfiguration><Rule><Status>On</Status></Rule></LifecycleConfiguration>"); code != 400 {
		t.Errorf("bad lifecycle accepted: %d", code)
	}
	lc := `<LifecycleConfiguration><Rule><ID>logs</ID><Status>Enabled</Status><Filter><Prefix>logs/</Prefix></Filter><Expiration><Days>7</Days></Expiration></Rule></LifecycleConfiguration>`
	if code, _ := do("PUT", "/b?lifecycle", lc); code != 200 {
		t.Errorf("put lifecycle: %d", code)
	}
	if code, body := do("GET", "/b?lifecycle", ""); code != 200 || body != lc {
		t.Errorf("get lifecycle: %d %s", code, body)
	}
	if code, _ := do("PUT", "/b?policy", "not json"); code != 400 {
		t.Errorf("bad policy accepted: %d", code)
	}
	if code, _ := do("PUT", "/b?policy", `{"Version":"2012-10-17","Statement":[]}`); code != 204 {
		t.Errorf("put policy: %d", code)
	}
	if b, _ := configs.Buckets("lifecycle"); len(b) != 1 || b[0] != "b" {
		t.Errorf("buckets with lifecycle = %v", b)
	}
	if code, _ := do("DELETE", "/b?policy", ""); code != 204 {
		t.Errorf("delete policy: %d", code)
	}
	if _, ok := configs.Get("b", "policy"); ok {
		t.Error("policy kept after delete")
	}
	// Deleting the bucket drops its configuration.
	do("DELETE", "/b", "")
	if _, ok := configs.Get("b", "lifecycle"); ok {
		t.Error("lifecycle kept after DeleteBucket")
	}
	// Other sub-resources still go to the store.
	before := backendCalls
	do("GET", "/b?versioning", "")
	if backendCalls != before+1 {
		t.Error("?versioning not passed through")
	}
}

func TestLifecycleRules(t *testing.T) {
	l, err := ParseLifecycle([]byte(`<LifecycleConfiguration>
<Rule><ID>a</ID><Status>Enabled</Status><Filter><And><Prefix>tmp/</Prefix><Tag><Key>k</Key><Value>v</Value></Tag><ObjectSizeGreaterThan>10</ObjectSizeGreaterThan></And></Filter><Expiration><Days>1</Days></Expiration></Rule>
<Rule><ID>b</ID><Status>Enabled</Status><Prefix>old/</Prefix><Expiration><Date>2026-01-01T00:00:00Z</Date></Expiration></Rule>
</LifecycleConfiguration>`))
	if err != nil {
		t.Fatal(err)
	}
	s := l.Rules[0].Selector()
	if !s.Matches("tmp/x", 11, map[string]string{"k": "v"}) || s.Matches("tmp/x", 10, map[string]string{"k": "v"}) ||
		s.Matches("tmp/x", 11, nil) || s.Matches("x", 11, map[string]string{"k": "v"}) {
		t.Errorf("selector %+v", s)
	}
	mod := time.Date(2026, 3, 1, 15, 0, 0, 0, time.UTC)
	if l.Rules[0].Expires(mod, mod.Add(23*time.Hour)) {
		t.Error("expired before due")
	}
	if !l.Rules[0].Expires(mod, time.Date(2026, 3, 3, 0, 0, 0, 0, time.UTC)) {
		t.Error("not expired at the midnight after 1 day")
	}
	if !l.Rules[1].Expires(mod, mod) || l.Rules[1].Selector().Prefix != "old/" {
		t.Error("date rule")
	}
	for _, bad := range []string{
		`<LifecycleConfiguration></LifecycleConfiguration>`,
		`<LifecycleConfiguration><Rule><Status>Enabled</Status><Expiration><Days>1</Days><Date>2026-01-01T00:00:00Z</Date></Expiration></Rule></LifecycleConfiguration>`,
		`<LifecycleConfiguration><Rule><Status>Enabled</Status><AbortIncompleteMultipartUpload><DaysAfterInitiation>0</DaysAfterInitiation></AbortIncompleteMultipartUpload></Rule></LifecycleConfiguration>`,
	} {
		if _, err := ParseLifecycle([]byte(bad)); err == nil {
			t.Errorf("accepted %s", bad)
		}
	}
}

func TestDecodeChunked(t *testing.T) {
	body := "a;chunk-signature=abc\r\n<Lifecycle\r\n5\r\n/>xyz\r\n0\r\nx-amz-checksum-crc32:AAAA\r\n\r\n"
	got, err := decodeChunked([]byte(body))
	if err != nil || string(got) != "<Lifecycle/>xyz" {
		t.Errorf("decoded %q, %v", got, err)
	}
	if _, err := decodeChunked([]byte("zz\r\n")); err == nil {
		t.Error("bad size accepted")
	}
}
