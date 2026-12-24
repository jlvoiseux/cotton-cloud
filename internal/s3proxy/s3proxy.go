// Package s3proxy fronts the S3 store for clients on the Mac.
//
// The store serves the S3 data plane; this proxy passes requests through,
// streaming bodies. It watches the two bucket
// control-plane calls whose effects the store cannot hold: the tags given
// to CreateBucket, which the AWS provider then reads back through S3
// Control (served by Cotton Cloud), and DeleteBucket, which drops them.
// It also keeps the bucket sub-resources the store lacks (lifecycle,
// policy, encryption, public access block, ownership controls): see
// Configs.
// Uploads signed chunk by chunk lose their signatures, which the store
// refuses (see dropStreamingSignature).
// Workloads on VPC networks go through the front instead (see FrontConfig).
//
// ListBuckets is answered from the store's filer (see ListBuckets).
//
// Path-style addressing, and virtual-hosted style on <bucket>.localhost
// (what SDKs use by default with an endpoint on localhost), turned into
// path style for the store.
package s3proxy

import (
	"bytes"
	"context"
	"encoding/xml"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
)

// Tags is where bucket tags are kept (the S3 Control records).
type Tags interface {
	SetBucketTags(bucket string, tags map[string]string) error
	DeleteBucketTags(bucket string) error
}

type createBucketConfiguration struct {
	Tags []struct {
		Key   string `xml:"Key"`
		Value string `xml:"Value"`
	} `xml:"Tags>Tag"`
}

// New returns a proxy to the store. backend returns the store's current
// address (it changes if the container is recreated); "" means not ready.
// configs, when not nil, keeps the sub-resources the store lacks. filer,
// when not nil, returns the store's filer address, which ListBuckets is
// answered from (see ListBuckets).
func New(backend func() string, tags Tags, configs *Configs, filer func() string) http.Handler {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	// Objects pass through as stored: asking for gzip on the client's
	// behalf would unpack those stored compressed.
	transport.DisableCompression = true
	transport.MaxIdleConnsPerHost = 128 // one host, many parallel transfers
	rp := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(r *httputil.ProxyRequest) {
			u, _ := url.Parse(backend())
			r.SetURL(u)
			r.Out.Host = u.Host
			dropStreamingSignature(r.Out.Header)
		},
		FlushInterval: -1,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if backend() == "" {
			http.Error(w, "S3 store not ready", http.StatusServiceUnavailable)
			return
		}
		if b := virtualBucket(r.Host); b != "" {
			r.URL.Path = "/" + b + r.URL.Path
			if r.URL.RawPath != "" {
				r.URL.RawPath = "/" + b + r.URL.RawPath
			}
		}
		if filer != nil && r.Method == http.MethodGet && strings.Trim(r.URL.Path, "/") == "" {
			if f := filer(); f != "" {
				serveListBuckets(w, r, f)
				return
			}
		}
		if configs != nil {
			if bucket, sub, ok := subResource(r); ok {
				serveSubResource(w, r, *configs, bucket, sub, func() (bool, error) { return bucketExists(r.Context(), backend(), bucket) })
				return
			}
		}
		bucket, isBucketCall := bucketOnly(r)
		switch {
		case isBucketCall && r.Method == http.MethodPut:
			body, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
			if err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			r.Body = io.NopCloser(bytes.NewReader(body))
			rec := &statusRecorder{ResponseWriter: w}
			rp.ServeHTTP(rec, r)
			if rec.ok() {
				var cfg createBucketConfiguration
				xml.Unmarshal(body, &cfg)
				t := map[string]string{}
				for _, tag := range cfg.Tags {
					t[tag.Key] = tag.Value
				}
				if err := tags.SetBucketTags(bucket, t); err != nil {
					slog.Error("record bucket tags", "bucket", bucket, "error", err)
				}
			}
		case isBucketCall && r.Method == http.MethodDelete:
			rec := &statusRecorder{ResponseWriter: w}
			rp.ServeHTTP(rec, r)
			if rec.ok() {
				if err := tags.DeleteBucketTags(bucket); err != nil {
					slog.Error("drop bucket tags", "bucket", bucket, "error", err)
				}
				if configs != nil {
					if err := configs.DeleteAll(bucket); err != nil {
						slog.Error("drop bucket configuration", "bucket", bucket, "error", err)
					}
				}
			}
		default:
			rp.ServeHTTP(w, r)
		}
	})
}

// bucketOnly reports whether r addresses a bucket itself (not an object,
// not a sub-resource such as ?tagging or ?versioning).
func bucketOnly(r *http.Request) (string, bool) {
	path := strings.Trim(r.URL.Path, "/")
	if path == "" || strings.Contains(path, "/") || r.URL.RawQuery != "" {
		return "", false
	}
	return path, true
}

// virtualBucket returns the bucket of a virtual-hosted-style request
// (<bucket>.localhost), or "".
func virtualBucket(hostport string) string {
	host := hostport
	if h, _, err := net.SplitHostPort(hostport); err == nil {
		host = h
	}
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if b, ok := strings.CutSuffix(host, ".localhost"); ok {
		return strings.TrimSuffix(b, ".s3")
	}
	return ""
}

// bucketExists asks the store (unsigned: the store serves the Mac's
// requests without checking signatures, as the proxy does).
func bucketExists(ctx context.Context, backend, bucket string) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodHead, strings.TrimSuffix(backend, "/")+"/"+url.PathEscape(bucket), nil)
	if err != nil {
		return false, err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return false, err
	}
	resp.Body.Close()
	return resp.StatusCode != http.StatusNotFound, nil
}

type statusRecorder struct {
	http.ResponseWriter
	status int
}

func (s *statusRecorder) WriteHeader(code int) {
	s.status = code
	s.ResponseWriter.WriteHeader(code)
}

func (s *statusRecorder) Write(b []byte) (int, error) {
	if s.status == 0 {
		s.status = http.StatusOK
	}
	return s.ResponseWriter.Write(b)
}

func (s *statusRecorder) ok() bool { return s.status >= 200 && s.status < 300 }
