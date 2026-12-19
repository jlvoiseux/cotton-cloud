package retention

import (
	"context"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/jlvoiseux/cotton_cloud/internal/s3proxy"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

type fakeObject struct {
	size int64
	mod  time.Time
	tags map[string]string
}

type fakeS3 struct {
	objects map[string]fakeObject // "bucket/key"
	uploads map[string]time.Time  // "bucket/key"
}

func (f *fakeS3) ListObjectsV2(_ context.Context, in *sdks3.ListObjectsV2Input, _ ...func(*sdks3.Options)) (*sdks3.ListObjectsV2Output, error) {
	out := &sdks3.ListObjectsV2Output{}
	var keys []string
	for k := range f.objects {
		if b, key, _ := strings.Cut(k, "/"); b == *in.Bucket {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, k := range keys {
		o := f.objects[*in.Bucket+"/"+k]
		out.Contents = append(out.Contents, types.Object{Key: aws.String(k), Size: aws.Int64(o.size), LastModified: aws.Time(o.mod)})
	}
	return out, nil
}

func (f *fakeS3) GetObjectTagging(_ context.Context, in *sdks3.GetObjectTaggingInput, _ ...func(*sdks3.Options)) (*sdks3.GetObjectTaggingOutput, error) {
	out := &sdks3.GetObjectTaggingOutput{}
	for k, v := range f.objects[*in.Bucket+"/"+*in.Key].tags {
		out.TagSet = append(out.TagSet, types.Tag{Key: aws.String(k), Value: aws.String(v)})
	}
	return out, nil
}

func (f *fakeS3) DeleteObjects(_ context.Context, in *sdks3.DeleteObjectsInput, _ ...func(*sdks3.Options)) (*sdks3.DeleteObjectsOutput, error) {
	for _, o := range in.Delete.Objects {
		delete(f.objects, *in.Bucket+"/"+*o.Key)
	}
	return &sdks3.DeleteObjectsOutput{}, nil
}

func (f *fakeS3) ListMultipartUploads(_ context.Context, in *sdks3.ListMultipartUploadsInput, _ ...func(*sdks3.Options)) (*sdks3.ListMultipartUploadsOutput, error) {
	out := &sdks3.ListMultipartUploadsOutput{}
	for k, t := range f.uploads {
		if b, key, _ := strings.Cut(k, "/"); b == *in.Bucket {
			out.Uploads = append(out.Uploads, types.MultipartUpload{Key: aws.String(key), UploadId: aws.String("u-" + key), Initiated: aws.Time(t)})
		}
	}
	return out, nil
}

func (f *fakeS3) AbortMultipartUpload(_ context.Context, in *sdks3.AbortMultipartUploadInput, _ ...func(*sdks3.Options)) (*sdks3.AbortMultipartUploadOutput, error) {
	delete(f.uploads, *in.Bucket+"/"+*in.Key)
	return &sdks3.AbortMultipartUploadOutput{}, nil
}

func TestS3Expiry(t *testing.T) {
	st, err := store.Open(filepath.Join(t.TempDir(), "s.db"))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 6, 10, 12, 0, 0, 0, time.UTC)
	old, recent := now.AddDate(0, 0, -10), now.Add(-time.Hour)
	f := &fakeS3{
		objects: map[string]fakeObject{
			"logs/app/a.log":  {10, old, nil},
			"logs/app/b.log":  {10, recent, nil},
			"logs/keep.txt":   {10, old, nil},
			"logs/tmp/t":      {10, old, map[string]string{"ttl": "short"}},
			"logs/tmp/u":      {10, old, map[string]string{"ttl": "long"}},
			"other/app/a.log": {10, old, nil}, // no lifecycle
		},
		uploads: map[string]time.Time{"logs/big": old, "logs/fresh": recent},
	}
	configs := s3proxy.Configs{Store: st}
	configs.Put("logs", "lifecycle", `<LifecycleConfiguration>
<Rule><ID>app</ID><Status>Enabled</Status><Filter><Prefix>app/</Prefix></Filter><Expiration><Days>7</Days></Expiration></Rule>
<Rule><ID>tmp</ID><Status>Enabled</Status><Filter><Tag><Key>ttl</Key><Value>short</Value></Tag></Filter><Expiration><Days>1</Days></Expiration></Rule>
<Rule><ID>off</ID><Status>Disabled</Status><Filter><Prefix>keep</Prefix></Filter><Expiration><Days>1</Days></Expiration></Rule>
<Rule><ID>mpu</ID><Status>Enabled</Status><Filter><Prefix></Prefix></Filter><AbortIncompleteMultipartUpload><DaysAfterInitiation>3</DaysAfterInitiation></AbortIncompleteMultipartUpload></Rule>
</LifecycleConfiguration>`)
	r := &S3{Configs: configs, Client: func() (S3API, bool) { return f, true }, Now: func() time.Time { return now }}
	res, err := r.Run(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	got := res.Expired["logs"]
	sort.Strings(got)
	if strings.Join(got, ",") != "app/a.log,tmp/t" {
		t.Errorf("expired = %v", got)
	}
	if len(f.objects) != 4 {
		t.Errorf("objects left = %v", f.objects)
	}
	if strings.Join(res.Aborted["logs"], ",") != "big" || len(f.uploads) != 1 {
		t.Errorf("aborted = %v, uploads left %v", res.Aborted, f.uploads)
	}
	if _, ok := f.objects["other/app/a.log"]; !ok {
		t.Error("bucket without lifecycle touched")
	}
}
