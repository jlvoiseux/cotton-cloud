package server

import (
	"net"
	"net/http"
	"strings"
)

// Local wraps a handler served on the Mac against web pages: binding to
// 127.0.0.1 keeps other machines out, not the browser. It refuses
//
//   - unsafe requests a browser sends on behalf of another site (by
//     Sec-Fetch-Site and Origin), which could otherwise delete a database
//     with a plain form post, and
//   - Host names other than loopback ones, IP addresses and Docker's names
//     for the host, which shuts out DNS rebinding.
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
		h.ServeHTTP(w, r)
	})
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
