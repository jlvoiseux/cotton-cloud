package server

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func TestLoadOrCreateToken(t *testing.T) {
	dir := t.TempDir()
	a, err := LoadOrCreateToken(dir)
	if err != nil || len(a) != 64 {
		t.Fatalf("token %q, %v", a, err)
	}
	fi, err := os.Stat(filepath.Join(dir, "token"))
	if err != nil || fi.Mode().Perm() != 0o600 {
		t.Fatalf("token file mode %v, %v", fi.Mode().Perm(), err)
	}
	b, err := LoadOrCreateToken(dir)
	if err != nil || b != a {
		t.Fatalf("second load %q, want %q (%v)", b, a, err)
	}
	if r, err := ReadToken(dir); err != nil || r != a {
		t.Fatalf("ReadToken %q, %v", r, err)
	}
}

func TestRequireToken(t *testing.T) {
	h := RequireToken("secret", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	for token, want := range map[string]int{"": 401, "wrong": 401, "secret": 200} {
		req := httptest.NewRequest(http.MethodGet, "/_cotton/usage", nil)
		if token != "" {
			req.Header.Set(TokenHeader, token)
		}
		w := httptest.NewRecorder()
		h.ServeHTTP(w, req)
		if w.Code != want {
			t.Errorf("token %q: %d, want %d", token, w.Code, want)
		}
	}
}
