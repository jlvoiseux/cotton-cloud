package server

import (
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestLocal(t *testing.T) {
	h := Local(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for _, c := range []struct {
		method, host string
		headers      map[string]string
		want         int
	}{
		{"POST", "127.0.0.1:4566", nil, 200},
		{"POST", "localhost:4566", nil, 200},
		{"PUT", "123456789012.localhost:4566", nil, 200},
		{"POST", "host.k3d.internal:4566", nil, 200},
		{"GET", "[::1]:4570", nil, 200},
		{"GET", "rebind.example.com:4566", nil, 403},
		{"POST", "127.0.0.1:4566", map[string]string{"Sec-Fetch-Site": "cross-site"}, 403},
		{"POST", "127.0.0.1:4570", map[string]string{"Origin": "https://example.com"}, 403},
		{"POST", "127.0.0.1:4570", map[string]string{"Sec-Fetch-Site": "same-origin"}, 200},
		{"GET", "127.0.0.1:4570", map[string]string{"Sec-Fetch-Site": "cross-site"}, 200},
		{"GET", "127.0.0.1:4573", map[string]string{"Upgrade": "websocket"}, 200},
		{"GET", "127.0.0.1:4573", map[string]string{"Upgrade": "websocket", "Origin": "http://127.0.0.1:4573"}, 200},
		{"GET", "127.0.0.1:4573", map[string]string{"Upgrade": "websocket", "Origin": "https://example.com"}, 403},
		{"GET", "127.0.0.1:4573", map[string]string{"Upgrade": "websocket", "Origin": "null"}, 403},
	} {
		r := httptest.NewRequest(c.method, "/", nil)
		r.Host = c.host
		for k, v := range c.headers {
			r.Header.Set(k, v)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != c.want {
			t.Errorf("%s %s %v: %d, want %d", c.method, c.host, c.headers, w.Code, c.want)
		}
	}
}
