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
	"sort"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Kind holds the tags of one resource, keyed by ARN.
const Kind = "s3control-tags"

const namespace = "http://awss3control.amazonaws.com/doc/2018-08-20/"

type tag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type listTagsResult struct {
	XMLName xml.Name `xml:"ListTagsForResourceResult"`
	Xmlns   string   `xml:"xmlns,attr"`
	Tags    []tag    `xml:"Tags>Tag"`
}

type tagResourceRequest struct {
	Tags []tag `xml:"Tags>Tag"`
}

func New(st *store.Store) http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /v20180820/tags/{arn...}", func(w http.ResponseWriter, r *http.Request) {
		tags := get(st, r.PathValue("arn"))
		res := listTagsResult{Xmlns: namespace, Tags: []tag{}}
		keys := make([]string, 0, len(tags))
		for k := range tags {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			res.Tags = append(res.Tags, tag{Key: k, Value: tags[k]})
		}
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
		arn := r.PathValue("arn")
		tags := get(st, arn)
		for _, t := range req.Tags {
			tags[t.Key] = t.Value
		}
		if err := put(st, arn, tags); err != nil {
			writeError(w, &aws.Error{Code: "InternalError", Message: err.Error(), Status: 500})
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	mux.HandleFunc("DELETE /v20180820/tags/{arn...}", func(w http.ResponseWriter, r *http.Request) {
		arn := r.PathValue("arn")
		tags := get(st, arn)
		for _, k := range r.URL.Query()["tagKeys"] {
			delete(tags, k)
		}
		if err := put(st, arn, tags); err != nil {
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
	arn := bucketARN(bucket)
	if _, err := b.Store.Get(Kind, arn); err == nil {
		if err := b.Store.Remove(Kind, arn); err != nil {
			return err
		}
	}
	return put(b.Store, arn, tags)
}

// Get returns a bucket's tags, however they were set (S3 Control's
// TagResource, as the AWS provider does, or PutBucketTagging).
func (b BucketTags) Get(bucket string) map[string]string { return get(b.Store, bucketARN(bucket)) }

func (b BucketTags) DeleteBucketTags(bucket string) error {
	if _, err := b.Store.Get(Kind, bucketARN(bucket)); err != nil {
		return nil
	}
	return b.Store.Remove(Kind, bucketARN(bucket))
}

func get(st *store.Store, arn string) map[string]string {
	o, err := st.Get(Kind, arn)
	if err != nil || o.Tags == nil {
		return map[string]string{}
	}
	return o.Tags
}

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

func writeError(w http.ResponseWriter, e *aws.Error) {
	w.Header().Set("Content-Type", "application/xml")
	w.WriteHeader(e.Status)
	xml.NewEncoder(w).Encode(struct {
		XMLName xml.Name `xml:"ErrorResponse"`
		Code    string   `xml:"Error>Code"`
		Message string   `xml:"Error>Message"`
	}{Code: e.Code, Message: e.Message})
}
