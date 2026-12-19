package console

import (
	"fmt"
	"io"
	"net/http"
	"path"
	"strings"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/jlvoiseux/cotton-cloud/internal/aws/s3control"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
)

func (c *Console) s3Routes() {
	c.mux.HandleFunc("GET /s3", c.handle(c.buckets))
	c.mux.HandleFunc("GET /s3/{bucket}", c.handle(c.objects))
	c.mux.HandleFunc("GET /s3/{bucket}/download", c.download)
}

// s3Client talks to the S3 endpoint the Mac uses.
func (c *Console) s3Client() *sdks3.Client { return sdkclient.S3(c.Region, c.S3URL()) }

type bucketView struct {
	Name    string
	Created time.Time
	Tags    map[string]string
}

func (c *Console) buckets(r *http.Request) (*page, error) {
	client := c.s3Client()
	out, err := client.ListBuckets(r.Context(), &sdks3.ListBucketsInput{})
	if err != nil {
		return nil, fmt.Errorf("list buckets: %s", apiMessage(err))
	}
	tags := s3control.BucketTags{Store: c.Store}
	var views []bucketView
	for _, b := range out.Buckets {
		// Tags live in Cotton Cloud's S3 Control records, not in the S3
		// store behind the proxy.
		name := sdkaws.ToString(b.Name)
		views = append(views, bucketView{Name: name, Created: sdkaws.ToTime(b.CreationDate), Tags: tags.Get(name)})
	}
	return &page{Name: "s3", Title: "S3 buckets", Nav: "s3", Data: views}, nil
}

type objectView struct {
	Key, Name string
	Size      int64
	Modified  time.Time
}

type crumb struct{ Name, Prefix string }

func (c *Console) objects(r *http.Request) (*page, error) {
	bucket, prefix := r.PathValue("bucket"), r.URL.Query().Get("prefix")
	out, err := c.s3Client().ListObjectsV2(r.Context(), &sdks3.ListObjectsV2Input{
		Bucket:    sdkaws.String(bucket),
		Prefix:    sdkaws.String(prefix),
		Delimiter: sdkaws.String("/"),
		MaxKeys:   sdkaws.Int32(1000),
	})
	if err != nil {
		return nil, notFound("list %s: %s", bucket, apiMessage(err))
	}
	var folders []crumb
	for _, p := range out.CommonPrefixes {
		full := sdkaws.ToString(p.Prefix)
		folders = append(folders, crumb{Name: strings.TrimPrefix(full, prefix), Prefix: full})
	}
	var objects []objectView
	for _, o := range out.Contents {
		key := sdkaws.ToString(o.Key)
		objects = append(objects, objectView{Key: key, Name: strings.TrimPrefix(key, prefix), Size: sdkaws.ToInt64(o.Size), Modified: sdkaws.ToTime(o.LastModified)})
	}
	// Breadcrumbs: one per folder level of the prefix.
	var crumbs []crumb
	acc := ""
	for _, part := range strings.Split(strings.TrimSuffix(prefix, "/"), "/") {
		if part == "" {
			continue
		}
		acc += part + "/"
		crumbs = append(crumbs, crumb{Name: part, Prefix: acc})
	}
	return &page{Name: "s3_bucket", Title: "Bucket " + bucket, Nav: "s3", Data: map[string]any{
		"Bucket": bucket, "Prefix": prefix, "Crumbs": crumbs, "Folders": folders, "Objects": objects,
		"Truncated": sdkaws.ToBool(out.IsTruncated),
	}}, nil
}

func (c *Console) download(w http.ResponseWriter, r *http.Request) {
	bucket, key := r.PathValue("bucket"), r.URL.Query().Get("key")
	out, err := c.s3Client().GetObject(r.Context(), &sdks3.GetObjectInput{Bucket: sdkaws.String(bucket), Key: sdkaws.String(key)})
	if err != nil {
		c.error(w, r, notFound("get %s/%s: %s", bucket, key, apiMessage(err)))
		return
	}
	defer out.Body.Close()
	if ct := sdkaws.ToString(out.ContentType); ct != "" {
		w.Header().Set("Content-Type", ct)
	}
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", path.Base(key)))
	io.Copy(w, out.Body)
}
