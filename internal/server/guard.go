package server

import (
	"net"
	"net/http"
	"net/url"
	"strings"
)

// Local wraps a handler served on the Mac against web pages: binding to
// 127.0.0.1 keeps other machines out, not the browser. It refuses
//
//   - unsafe requests a browser sends on behalf of another site (by
//     Sec-Fetch-Site and Origin), which could otherwise delete a database
//     with a plain form post, and
//   - Host names other than loopback ones, IP addresses and Docker's names
//     for the host, which shuts out DNS rebinding, and
//   - WebSocket handshakes from another site's page, which the browser
//     sends as plain GETs with that page's Origin (Headlamp's exec and
//     log streams are WebSockets).
//
// AWS SDKs, the CLI and OpenTofu send neither header and use one of these
// hosts.
func Local(h http.Handler) http.Handler {
	h = http.NewCrossOriginProtection().Handler(h)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if !localHost(r.Host) {
			http.Error(w, "cotton cloud: host not allowed: "+r.Host, http.StatusForbidden)
			return
		}
		if r.Header.Get("Upgrade") != "" && !localOrigin(r.Header.Get("Origin")) {
			http.Error(w, "cotton cloud: cross-site WebSocket refused", http.StatusForbidden)
			return
		}
		h.ServeHTTP(w, r)
	})
}

// localOrigin reports an Origin header from a page served by the Mac, or
// none (clients other than browsers).
func localOrigin(origin string) bool {
	if origin == "" {
		return true
	}
	u, err := url.Parse(origin)
	return err == nil && u.Host != "" && localHost(u.Host)
}

func localHost(hostport string) bool {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	switch {
	case net.ParseIP(strings.Trim(host, "[]")) != nil:
		return true
	case host == "localhost", strings.HasSuffix(host, ".localhost"):
		return true // S3 Control prefixes the account ID
	case host == "host.docker.internal", host == "host.k3d.internal":
		return true // containers and cluster nodes
	}
	return false
}
