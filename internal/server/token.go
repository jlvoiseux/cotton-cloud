package server

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
)

// TokenHeader carries the operator token: the secret in the data directory
// that the cotton CLI sends to the operator endpoints (backups, environments,
// the budget). Every container on the Mac can reach the API through
// host.docker.internal; the token keeps those endpoints to whoever can read
// the data directory.
const TokenHeader = "X-Cotton-Token"

const tokenFile = "token"

// LoadOrCreateToken returns the data directory's operator token, creating it
// (0600) on first use.
func LoadOrCreateToken(dataDir string) (string, error) {
	path := filepath.Join(dataDir, tokenFile)
	if t, err := ReadToken(dataDir); err == nil {
		return t, os.Chmod(path, 0o600)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return "", err
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	t := hex.EncodeToString(b)
	if err := os.WriteFile(path, []byte(t+"\n"), 0o600); err != nil {
		return "", err
	}
	return t, nil
}

// ReadToken reads the operator token cotton serve wrote in dataDir.
func ReadToken(dataDir string) (string, error) {
	b, err := os.ReadFile(filepath.Join(dataDir, tokenFile))
	if err != nil {
		return "", err
	}
	t := strings.TrimSpace(string(b))
	if t == "" {
		return "", fmt.Errorf("%s is empty", filepath.Join(dataDir, tokenFile))
	}
	return t, nil
}

// RequireToken refuses requests that do not carry token in TokenHeader.
func RequireToken(token string, h http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got := r.Header.Get(TokenHeader)
		if subtle.ConstantTimeCompare([]byte(got), []byte(token)) != 1 {
			http.Error(w, "cotton cloud: this endpoint needs the operator token ("+TokenHeader+"), which the cotton CLI reads from the data directory", http.StatusUnauthorized)
			return
		}
		h.ServeHTTP(w, r)
	})
}
