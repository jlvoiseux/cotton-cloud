package protocol

import (
	"net/http"
	"strings"
)

// SigV4Info is the credential scope of a SigV4-signed request. Cotton Cloud
// does not verify signatures; it reads the scope to route the request.
type SigV4Info struct {
	AccessKey string
	Service   string
	Region    string
}

func ParseSigV4(r *http.Request) SigV4Info {
	if auth := r.Header.Get("Authorization"); auth != "" {
		if info, ok := parseSigV4Header(auth); ok {
			return info
		}
	}
	// Presigned URLs carry the scope in the query string.
	if cred := r.URL.Query().Get("X-Amz-Credential"); cred != "" {
		if info, ok := parseCredential(cred); ok {
			return info
		}
	}
	// Fallback: unsigned JSON-protocol requests name the service in the target.
	if target := r.Header.Get("X-Amz-Target"); target != "" {
		if service := serviceFromTarget(target); service != "" {
			return SigV4Info{Service: service}
		}
	}
	return SigV4Info{}
}

func parseSigV4Header(auth string) (SigV4Info, bool) {
	// Format: AWS4-HMAC-SHA256 Credential=AKID/date/region/service/aws4_request, ...
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256") {
		return SigV4Info{}, false
	}
	idx := strings.Index(auth, "Credential=")
	if idx < 0 {
		return SigV4Info{}, false
	}
	cred := auth[idx+len("Credential="):]
	if end := strings.Index(cred, ","); end >= 0 {
		cred = cred[:end]
	}
	return parseCredential(strings.TrimSpace(cred))
}

// parseCredential parses AKID/date/region/service/aws4_request.
func parseCredential(cred string) (SigV4Info, bool) {
	parts := strings.Split(cred, "/")
	if len(parts) < 4 {
		return SigV4Info{}, false
	}
	return SigV4Info{AccessKey: parts[0], Region: parts[2], Service: parts[3]}, true
}

func serviceFromTarget(target string) string {
	prefix, _, _ := strings.Cut(target, ".")
	return jsonTargetPrefixToService[prefix]
}
