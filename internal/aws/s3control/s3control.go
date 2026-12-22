// Package s3control serves the S3 Control tagging operations.
//
// S3 itself is served by the S3 store, but the AWS provider reads and writes
// bucket tags through S3 Control (ListTagsForResource, TagResource,
// UntagResource) once it knows the account ID, and passes the initial tags
// to CreateBucket. The store keeps neither, so bucket tags are control-plane
// records here, fed by S3 Control and by the S3 proxy (CreateBucket,
// DeleteBucket).
package s3control

import (
	"encoding/xml"
	"io"
	"net/http"
	"sync"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Kind holds the tags of one resource, keyed by ARN.
const Kind = "s3control-tags"

const namespace = "http://awss3control.amazonaws.com/doc/2018-08-20/"

type listTagsResult struct {
	XMLName xml.Name  `xml:"ListTagsForResourceResult"`
	Xmlns   string    `xml:"xmlns,attr"`
	Tags    []aws.Tag `xml:"Tags>Tag"`
}

type tagResourceRequest struct {
	Tags []aws.Tag `xml:"Tags>Tag"`
}

func New(st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v20180820/tags/{arn...}", func(w http.ResponseWriter, r *http.Request) {
		res := listTagsResult{Xmlns: namespace, Tags: aws.SortedTags(get(st, r.PathValue("arn")))}
		w.Header().Set("Content-Type", "application/xml")
		w.Write([]byte(xml.Header))
		xml.NewEncoder(w).Encode(res)
	})
	mux.HandleFunc("POST /v20180820/tags/{arn...}", func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		var req tagResourceRequest
		if err := xml.Unmarshal(body, &req); err != nil {
			writeError(w, &aws.Error{Code: "MalformedXML", Message: err.Error(), Status: http.StatusBadRequest})
			return
		}
		set := map[string]string{}
		for _, t := range req.Tags {
			set[t.Key] = t.Value
		}
		if err := update(st, r.PathValue("arn"), set, nil); err != nil {
			writeError(w, &aws.Error{Code: "InternalError", Message: err.Error(), Status: 500})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /v20180820/tags/{arn...}", func(w http.ResponseWriter, r *http.Request) {
		if err := update(st, r.PathValue("arn"), nil, r.URL.Query()["tagKeys"]); err != nil {
			writeError(w, &aws.Error{Code: "InternalError", Message: err.Error(), Status: 500})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, aws.NotImplemented("s3control", r.Method+" "+r.URL.Path))
	})
	return mux
}

// BucketTags adapts the records to the S3 proxy.
type BucketTags struct{ Store *store.Store }

func bucketARN(bucket string) string { return "arn:aws:s3:::" + bucket }

func (b BucketTags) SetBucketTags(bucket string, tags map[string]string) error {
	mu.Lock()
	defer mu.Unlock()
	return put(b.Store, bucketARN(bucket), tags)
}

// Get returns a bucket's tags, however they were set (S3 Control's
// TagResource, as the AWS provider does, or PutBucketTagging).
func (b BucketTags) Get(bucket string) map[string]string { return get(b.Store, bucketARN(bucket)) }

func (b BucketTags) DeleteBucketTags(bucket string) error {
	return b.SetBucketTags(bucket, nil)
}

// mu makes put and update, which look before they write, atomic: S3
// Control and the S3 proxy call them at once.
var mu sync.Mutex

func get(st *store.Store, arn string) map[string]string {
	o, err := st.Get(Kind, arn)
	if err != nil {
		return map[string]string{}
	}
	return o.Tags
}

// put replaces a resource's tags; the record exists while it has some.
func put(st *store.Store, arn string, tags map[string]string) error {
	if _, err := st.Get(Kind, arn); err != nil {
		if len(tags) == 0 {
			return nil
		}
		_, err = st.Create(Kind, arn, "", struct{}{}, tags)
		return err
	}
	if len(tags) == 0 {
		return st.Remove(Kind, arn)
	}
	return st.SetTags(Kind, arn, tags)
}

// update changes a resource's tags.
func update(st *store.Store, arn string, set map[string]string, remove []string) error {
	mu.Lock()
	defer mu.Unlock()
	tags, err := st.UpdateTags(Kind, arn, set, remove)
	if apierr.IsNotFound(err) {
		return put(st, arn, set)
	}
	if err == nil && len(tags) == 0 {
		return st.Remove(Kind, arn)
	}
	return err
}

func writeError(w http.ResponseWriter, e *aws.Error) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(e.Status)
	xml.NewEncoder(w).Encode(struct {
		XMLName xml.Name `xml:"ErrorResponse"`
		Code    string   `xml:"Error>Code"`
		Message string   `xml:"Error>Message"`
	}{Code: e.Code, Message: e.Message})
}
