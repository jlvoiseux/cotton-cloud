package s3proxy

import (
	"bytes"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strings"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// KindBucketConfig is a bucket sub-resource the store does not hold,
// kept by Cotton Cloud: its id is "<bucket>?<sub-resource>", its parent
// the bucket, its spec the XML document as given.
const KindBucketConfig = "s3-bucket-config"

// BucketConfig is a kept sub-resource.
type BucketConfig struct {
	Body string `json:"body"`
}

// Sub-resources Cotton Cloud keeps. The lifecycle configuration is real
// (internal/retention expires objects by it); the others are records, as
// IAM and KMS are not modeled.
var subResources = map[string]struct {
	missingCode, missingMessage string
	// Default is what a bucket without one reports, as AWS gives every
	// new bucket encryption and enforced ownership.
	Default string
	Root    string // the document's root element
}{
	"lifecycle": {"NoSuchLifecycleConfiguration", "the bucket has no lifecycle rules", "", "LifecycleConfiguration"},
	"policy":    {"NoSuchBucketPolicy", "the bucket has no policy", "", ""},
	"encryption": {"ServerSideEncryptionConfigurationNotFoundError", "the bucket has no encryption settings",
		`<ServerSideEncryptionConfiguration xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ApplyServerSideEncryptionByDefault><SSEAlgorithm>AES256</SSEAlgorithm></ApplyServerSideEncryptionByDefault><BucketKeyEnabled>false</BucketKeyEnabled></Rule></ServerSideEncryptionConfiguration>`,
		"ServerSideEncryptionConfiguration"},
	"publicAccessBlock": {"NoSuchPublicAccessBlockConfiguration", "the bucket has no public access block", "", "PublicAccessBlockConfiguration"},
	"ownershipControls": {"OwnershipControlsNotFoundError", "the bucket has no ownership controls",
		`<OwnershipControls xmlns="http://s3.amazonaws.com/doc/2006-03-01/"><Rule><ObjectOwnership>BucketOwnerEnforced</ObjectOwnership></Rule></OwnershipControls>`,
		"OwnershipControls"},
}

// Configs keeps sub-resources in the store.
type Configs struct{ Store *store.Store }

func configID(bucket, sub string) string { return bucket + "?" + sub }

// Get returns a bucket's sub-resource document.
func (c Configs) Get(bucket, sub string) (string, bool) {
	o, err := c.Store.Get(KindBucketConfig, configID(bucket, sub))
	if err != nil {
		return "", false
	}
	var cfg BucketConfig
	o.DecodeSpec(&cfg)
	return cfg.Body, true
}

func (c Configs) Put(bucket, sub, body string) error {
	id := configID(bucket, sub)
	if _, err := c.Store.Get(KindBucketConfig, id); err == nil {
		return c.Store.UpdateSpec(KindBucketConfig, id, BucketConfig{Body: body})
	}
	o, err := c.Store.Create(KindBucketConfig, id, bucket, BucketConfig{Body: body}, nil)
	if err == nil {
		c.Store.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive})
	}
	return err
}

func (c Configs) Delete(bucket, sub string) error {
	if _, err := c.Store.Get(KindBucketConfig, configID(bucket, sub)); err != nil {
		return nil
	}
	return c.Store.Remove(KindBucketConfig, configID(bucket, sub))
}

// DeleteAll drops a deleted bucket's sub-resources.
func (c Configs) DeleteAll(bucket string) error {
	objs, err := c.Store.ListChildren(KindBucketConfig, bucket)
	if err != nil {
		return err
	}
	for _, o := range objs {
		if err := c.Store.Remove(o.Kind, o.ID); err != nil {
			return err
		}
	}
	return nil
}

// Buckets lists the buckets with a sub-resource.
func (c Configs) Buckets(sub string) ([]string, error) {
	objs, err := c.Store.List(KindBucketConfig)
	if err != nil {
		return nil, err
	}
	var out []string
	for _, o := range objs {
		if b, s, _ := strings.Cut(o.ID, "?"); s == sub {
			out = append(out, b)
		}
	}
	sort.Strings(out)
	return out, nil
}

// subResource reports the kept sub-resource a request addresses.
func subResource(r *http.Request) (bucket, sub string, ok bool) {
	path := strings.Trim(r.URL.Path, "/")
	if path == "" || strings.Contains(path, "/") {
		return "", "", false
	}
	q := r.URL.Query()
	if len(q) != 1 {
		return "", "", false
	}
	for name := range subResources {
		if q.Has(name) {
			return path, name, true
		}
	}
	return "", "", false
}

func s3Error(w http.ResponseWriter, status int, code, message, resource string) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(status)
	io.WriteString(w, xml.Header)
	xml.NewEncoder(w).Encode(struct {
		XMLName                 xml.Name `xml:"Error"`
		Code, Message, Resource string
	}{Code: code, Message: message, Resource: resource})
}

// serveSubResource answers GET, PUT and DELETE of a kept sub-resource,
// once the bucket is known to exist (exists asks the store).
func serveSubResource(w http.ResponseWriter, r *http.Request, configs Configs, bucket, sub string, exists func() (bool, error)) {
	if ok, err := exists(); err != nil {
		s3Error(w, http.StatusServiceUnavailable, "ServiceUnavailable", err.Error(), "/"+bucket)
		return
	} else if !ok {
		s3Error(w, http.StatusNotFound, "NoSuchBucket", "no such bucket", "/"+bucket)
		return
	}
	info := subResources[sub]
	switch r.Method {
	case http.MethodGet:
		body, ok := configs.Get(bucket, sub)
		if !ok {
			if info.Default == "" {
				s3Error(w, http.StatusNotFound, info.missingCode, info.missingMessage, "/"+bucket)
				return
			}
			body = info.Default
		}
		if sub == "policy" {
			w.Header().Set("Content-Type", "application/json")
		} else {
			w.Header().Set("Content-Type", "application/xml")
		}
		io.WriteString(w, body)
	case http.MethodPut:
		b, err := io.ReadAll(io.LimitReader(r.Body, 1<<20))
		if err == nil && chunked(r) {
			b, err = decodeChunked(b)
		}
		if err != nil {
			s3Error(w, http.StatusBadRequest, "IncompleteBody", err.Error(), "/"+bucket)
			return
		}
		if err := validate(sub, info.Root, b); err != nil {
			if apierr.IsNotImplemented(err) {
				s3Error(w, http.StatusNotImplemented, aws.NotImplementedCode, err.Error(), "/"+bucket)
				return
			}
			code := "MalformedXML"
			if sub == "policy" {
				code = "MalformedPolicy"
			}
			s3Error(w, http.StatusBadRequest, code, err.Error(), "/"+bucket)
			return
		}
		if err := configs.Put(bucket, sub, string(b)); err != nil {
			s3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+bucket)
			return
		}
		if sub == "policy" {
			w.WriteHeader(http.StatusNoContent)
		}
	case http.MethodDelete:
		if err := configs.Delete(bucket, sub); err != nil {
			s3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/"+bucket)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	default:
		s3Error(w, http.StatusMethodNotAllowed, "MethodNotAllowed", "method not supported here", "/"+bucket)
	}
}

func validate(sub, root string, b []byte) error {
	if sub == "policy" {
		if !jsonObject(b) {
			return fmt.Errorf("policy: not a JSON object")
		}
		return nil
	}
	if sub == "lifecycle" {
		_, err := ParseLifecycle(b)
		return err
	}
	d := xml.NewDecoder(bytes.NewReader(b))
	for {
		tok, err := d.Token()
		if err != nil {
			return fmt.Errorf("malformed XML")
		}
		if se, ok := tok.(xml.StartElement); ok {
			if se.Name.Local != root {
				return fmt.Errorf("the XML root element must be %s", root)
			}
			return nil
		}
	}
}

func jsonObject(b []byte) bool {
	b = bytes.TrimSpace(b)
	return len(b) > 1 && b[0] == '{'
}

// chunked reports an aws-chunked body (SigV4 streaming, or a trailing
// checksum), which carries the document in chunks.
func chunked(r *http.Request) bool {
	return strings.Contains(r.Header.Get("Content-Encoding"), "aws-chunked") ||
		strings.HasPrefix(r.Header.Get("X-Amz-Content-Sha256"), "STREAMING-")
}

// decodeChunked joins aws-chunked chunks: "size-hex[;ext]\r\ndata\r\n"
// up to a zero-size chunk, then trailers.
func decodeChunked(b []byte) ([]byte, error) {
	var out []byte
	for {
		line, rest, ok := bytes.Cut(b, []byte("\r\n"))
		if !ok {
			return nil, fmt.Errorf("malformed aws-chunked body")
		}
		sizeHex, _, _ := bytes.Cut(line, []byte(";"))
		var size int
		if _, err := fmt.Sscanf(string(bytes.TrimSpace(sizeHex)), "%x", &size); err != nil {
			return nil, fmt.Errorf("malformed aws-chunked size %q", sizeHex)
		}
		if size == 0 {
			return out, nil
		}
		if len(rest) < size {
			return nil, fmt.Errorf("short aws-chunked body")
		}
		out = append(out, rest[:size]...)
		b = bytes.TrimPrefix(rest[size:], []byte("\r\n"))
	}
}
