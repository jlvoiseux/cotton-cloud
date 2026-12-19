package s3proxy

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

// fakeFiler serves /buckets/ as the SeaweedFS filer does, two entries a page.
func fakeFiler(t *testing.T) *httptest.Server {
	t.Helper()
	pages := map[string]string{
		"": `{"Path":"/buckets","Entries":[
			{"FullPath":"/buckets/alpha","Crtime":"2026-12-19T18:00:01Z","Mode":2147484159},
			{"FullPath":"/buckets/stray-file","Crtime":"2026-12-19T18:00:01Z","Mode":432}],
			"ShouldDisplayLoadMore":true,"LastFileName":"stray-file"}`,
		"stray-file": `{"Path":"/buckets","Entries":[
			{"FullPath":"/buckets/beta","Crtime":"2026-12-20T09:30:00Z","Mode":2147484159}],
			"ShouldDisplayLoadMore":false,"LastFileName":"beta"}`,
	}
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/buckets/" || r.Header.Get("Accept") != "application/json" {
			http.NotFound(w, r)
			return
		}
		page, ok := pages[r.URL.Query().Get("lastFileName")]
		if !ok {
			t.Errorf("unexpected page %q", r.URL.RawQuery)
		}
		w.Write([]byte(page))
	}))
}

func TestListBucketsFromFiler(t *testing.T) {
	filer := fakeFiler(t)
	defer filer.Close()
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("ListBuckets reached the store: %s %s", r.Method, r.URL)
	}))
	defer backend.Close()
	proxy := httptest.NewServer(New(func() string { return backend.URL }, &memTags{}, nil, func() string { return filer.URL }))
	defer proxy.Close()

	client := sdks3.NewFromConfig(sdkaws.Config{Region: "us-east-1",
		Credentials: credentials.NewStaticCredentialsProvider("a", "b", "")}, func(o *sdks3.Options) {
		o.BaseEndpoint = sdkaws.String(proxy.URL)
		o.UsePathStyle = true
	})
	out, err := client.ListBuckets(context.Background(), &sdks3.ListBucketsInput{})
	if err != nil {
		t.Fatal(err)
	}
	if len(out.Buckets) != 2 || *out.Buckets[0].Name != "alpha" || *out.Buckets[1].Name != "beta" {
		t.Fatalf("buckets = %+v", out.Buckets)
	}
	if got := out.Buckets[1].CreationDate.UTC().Format("2006-01-02T15:04"); got != "2026-12-20T09:30" {
		t.Errorf("creation date = %s", got)
	}
	out, err = client.ListBuckets(context.Background(), &sdks3.ListBucketsInput{Prefix: sdkaws.String("b")})
	if err != nil || len(out.Buckets) != 1 || *out.Buckets[0].Name != "beta" {
		t.Fatalf("prefix: %+v %v", out.Buckets, err)
	}
}

func TestListBucketsNoBucketsDir(t *testing.T) {
	filer := httptest.NewServer(http.NotFoundHandler())
	defer filer.Close()
	got, err := ListBuckets(context.Background(), filer.URL)
	if err != nil || len(got) != 0 {
		t.Fatalf("got %v, %v", got, err)
	}
}
