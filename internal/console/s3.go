package console

import (
	"fmt"
	"io"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

func (c *Console) s3Routes() {
	c.mux.HandleFunc("GET /s3", c.handle(c.buckets))
	c.mux.HandleFunc("GET /s3/{bucket}", c.handle(c.objects))
	c.mux.HandleFunc("GET /s3/{bucket}/download", c.download)
	c.mux.HandleFunc("POST /s3/{bucket}/upload", c.handle(c.upload))
	c.mux.HandleFunc("POST /s3/{bucket}/delete", c.handle(c.deleteObject))
}

// s3Client talks to the S3 endpoint the Mac uses, path-style.
func (c *Console) s3Client() *sdks3.Client {
	cfg := c.awsConfig()
	cfg.BaseEndpoint = sdkaws.String(c.S3URL())
	return sdks3.NewFromConfig(cfg, func(o *sdks3.Options) { o.UsePathStyle = true })
}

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
	var views []bucketView
	for _, b := range out.Buckets {
		v := bucketView{Name: sdkaws.ToString(b.Name), Created: sdkaws.ToTime(b.CreationDate), Tags: map[string]string{}}
		if t, err := client.GetBucketTagging(r.Context(), &sdks3.GetBucketTaggingInput{Bucket: b.Name}); err == nil {
			for _, tag := range t.TagSet {
				v.Tags[sdkaws.ToString(tag.Key)] = sdkaws.ToString(tag.Value)
			}
		}
		views = append(views, v)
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

func (c *Console) upload(r *http.Request) (*page, error) {
	bucket, prefix := r.PathValue("bucket"), r.FormValue("prefix")
	f, h, err := r.FormFile("file")
	if err != nil {
		return nil, badRequest("choose a file to upload")
	}
	defer f.Close()
	_, err = c.s3Client().PutObject(r.Context(), &sdks3.PutObjectInput{
		Bucket:        sdkaws.String(bucket),
		Key:           sdkaws.String(prefix + h.Filename),
		Body:          f,
		ContentLength: sdkaws.Int64(h.Size),
		ContentType:   sdkaws.String(h.Header.Get("Content-Type")),
	})
	if err != nil {
		return nil, badRequest("upload: %s", apiMessage(err))
	}
	return redirect(bucketURL(bucket, prefix)), nil
}

func (c *Console) deleteObject(r *http.Request) (*page, error) {
	bucket, key := r.PathValue("bucket"), r.FormValue("key")
	if _, err := c.s3Client().DeleteObject(r.Context(), &sdks3.DeleteObjectInput{Bucket: sdkaws.String(bucket), Key: sdkaws.String(key)}); err != nil {
		return nil, badRequest("delete: %s", apiMessage(err))
	}
	return redirect(bucketURL(bucket, r.FormValue("prefix"))), nil
}

func bucketURL(bucket, prefix string) string {
	u := "/s3/" + url.PathEscape(bucket)
	if prefix != "" {
		u += "?prefix=" + url.QueryEscape(prefix)
	}
	return u
}
