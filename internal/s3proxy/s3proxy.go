// Package s3proxy fronts the S3 store for clients on the Mac.
//
// The store serves the S3 data plane; this proxy passes every request
// through untouched, streaming bodies. It only watches the two bucket
// control-plane calls whose effects the store cannot hold: the tags given
// to CreateBucket, which the AWS provider then reads back through S3
// Control (served by Cotton Cloud), and DeleteBucket, which drops them.
// Workloads on VPC networks talk to the store directly.
//
// Path-style addressing only (s3_use_path_style / use_path_style).
package s3proxy

import (
	"bytes"
	"encoding/xml"
	"io"
	"log/slog"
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
func New(backend func() string, tags Tags) http.Handler {
	rp := &httputil.ReverseProxy{
		Rewrite: func(r *httputil.ProxyRequest) {
			u, _ := url.Parse(backend())
			r.SetURL(u)
			r.Out.Host = u.Host
		},
		FlushInterval: -1,
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if backend() == "" {
			http.Error(w, "S3 store not ready", http.StatusServiceUnavailable)
			return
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
