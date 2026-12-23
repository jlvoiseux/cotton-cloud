package s3proxy

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// Uploads signed chunk by chunk reach the store as unsigned ones, which it
// decodes; other requests keep their signature.
func TestStreamingSignatureIsDropped(t *testing.T) {
	var got http.Header
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { got = r.Header }))
	defer backend.Close()
	proxy := httptest.NewServer(New(func() string { return backend.URL }, &memTags{}, nil, nil))
	defer proxy.Close()
	for _, c := range []struct{ payload, want, auth string }{
		{"STREAMING-AWS4-HMAC-SHA256-PAYLOAD", unsignedStreaming, ""},
		{"STREAMING-AWS4-HMAC-SHA256-PAYLOAD-TRAILER", unsignedStreaming, ""},
		{unsignedStreaming, unsignedStreaming, ""},
		{"UNSIGNED-PAYLOAD", "UNSIGNED-PAYLOAD", "AWS4-HMAC-SHA256 x"},
		{"", "", "AWS4-HMAC-SHA256 x"},
	} {
		req, _ := http.NewRequest("PUT", proxy.URL+"/bucket/key", strings.NewReader("5;chunk-signature=0\r\nhello\r\n0;chunk-signature=0\r\n\r\n"))
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 x")
		if c.payload != "" {
			req.Header.Set("X-Amz-Content-Sha256", c.payload)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		resp.Body.Close()
		if got.Get("X-Amz-Content-Sha256") != c.want || got.Get("Authorization") != c.auth {
			t.Errorf("%q reached the store as %q, signed %q", c.payload, got.Get("X-Amz-Content-Sha256"), got.Get("Authorization"))
		}
	}
}
