package retention

import (
	"context"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"

	"github.com/jlvoiseux/cotton_cloud/internal/s3proxy"
)

// S3API is the part of the S3 client the expiry runner uses.
type S3API interface {
	ListObjectsV2(context.Context, *sdks3.ListObjectsV2Input, ...func(*sdks3.Options)) (*sdks3.ListObjectsV2Output, error)
	GetObjectTagging(context.Context, *sdks3.GetObjectTaggingInput, ...func(*sdks3.Options)) (*sdks3.GetObjectTaggingOutput, error)
	DeleteObjects(context.Context, *sdks3.DeleteObjectsInput, ...func(*sdks3.Options)) (*sdks3.DeleteObjectsOutput, error)
	ListMultipartUploads(context.Context, *sdks3.ListMultipartUploadsInput, ...func(*sdks3.Options)) (*sdks3.ListMultipartUploadsOutput, error)
	AbortMultipartUpload(context.Context, *sdks3.AbortMultipartUploadInput, ...func(*sdks3.Options)) (*sdks3.AbortMultipartUploadOutput, error)
}

// S3 applies the buckets' lifecycle configurations: objects past their
// Expiration are deleted, and multipart uploads older than
// AbortIncompleteMultipartUpload are aborted. S3 does this about once a
// day; Cotton Cloud's runner is called hourly.
type S3 struct {
	Configs s3proxy.Configs
	// Client returns a client for the store; false while it is down.
	Client func() (S3API, bool)
	Now    func() time.Time
}

// S3Result is what a run removed, by bucket.
type S3Result struct {
	Expired map[string][]string
	Aborted map[string][]string // keys whose uploads were aborted
}

func (s *S3) Run(ctx context.Context) (S3Result, error) {
	res := S3Result{Expired: map[string][]string{}, Aborted: map[string][]string{}}
	client, ok := s.Client()
	if !ok {
		return res, nil
	}
	buckets, err := s.Configs.Buckets("lifecycle")
	if err != nil {
		return res, err
	}
	now := time.Now()
	if s.Now != nil {
		now = s.Now()
	}
	var firstErr error
	for _, b := range buckets {
		body, ok := s.Configs.Get(b, "lifecycle")
		if !ok {
			continue
		}
		l, err := s3proxy.ParseLifecycle([]byte(body))
		if err != nil {
			continue // checked when put; a stale record is not an error
		}
		expired, aborted, err := s.bucket(ctx, client, b, l, now)
		if len(expired) > 0 {
			res.Expired[b] = expired
		}
		if len(aborted) > 0 {
			res.Aborted[b] = aborted
		}
		if err != nil {
			slog.Error("s3 lifecycle", "bucket", b, "error", err)
			if firstErr == nil {
				firstErr = fmt.Errorf("bucket %s: %w", b, err)
			}
		}
	}
	return res, firstErr
}

func (s *S3) bucket(ctx context.Context, c S3API, bucket string, l s3proxy.Lifecycle, now time.Time) (expired, aborted []string, err error) {
	var expiring, aborting []s3proxy.LifecycleRule
	for _, r := range l.Rules {
		if r.Status != "Enabled" {
			continue
		}
		if r.Expiration != nil && !r.Expiration.ExpiredObjectDeleteMarker {
			expiring = append(expiring, r)
		}
		if r.AbortIncompleteMultipartUpload != nil {
			aborting = append(aborting, r)
		}
	}
	if len(expiring) > 0 {
		expired, err = s.expire(ctx, c, bucket, expiring, now)
		if err != nil {
			return expired, nil, err
		}
	}
	if len(aborting) > 0 {
		aborted, err = s.abort(ctx, c, bucket, aborting, now)
	}
	return expired, aborted, err
}

func (s *S3) expire(ctx context.Context, c S3API, bucket string, rules []s3proxy.LifecycleRule, now time.Time) ([]string, error) {
	var doomed []string
	p := sdks3.NewListObjectsV2Paginator(c, &sdks3.ListObjectsV2Input{Bucket: aws.String(bucket)})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return nil, err
		}
		for _, o := range page.Contents {
			key, size, mod := aws.ToString(o.Key), aws.ToInt64(o.Size), aws.ToTime(o.LastModified)
			var tags map[string]string
			for _, r := range rules {
				sel := r.Selector()
				if len(sel.Tags) > 0 && tags == nil {
					out, err := c.GetObjectTagging(ctx, &sdks3.GetObjectTaggingInput{Bucket: aws.String(bucket), Key: o.Key})
					if err != nil {
						return nil, err
					}
					tags = map[string]string{}
					for _, t := range out.TagSet {
						tags[aws.ToString(t.Key)] = aws.ToString(t.Value)
					}
				}
				if sel.Matches(key, size, tags) && r.Expires(mod, now) {
					doomed = append(doomed, key)
					break
				}
			}
		}
	}
	for i := 0; i < len(doomed); i += 1000 {
		batch := doomed[i:min(i+1000, len(doomed))]
		ids := make([]types.ObjectIdentifier, len(batch))
		for j, k := range batch {
			ids[j] = types.ObjectIdentifier{Key: aws.String(k)}
		}
		out, err := c.DeleteObjects(ctx, &sdks3.DeleteObjectsInput{Bucket: aws.String(bucket),
			Delete: &types.Delete{Objects: ids, Quiet: aws.Bool(true)}})
		if err != nil {
			return doomed[:i], err
		}
		if len(out.Errors) > 0 {
			return doomed[:i], fmt.Errorf("delete %s: %s", aws.ToString(out.Errors[0].Key), aws.ToString(out.Errors[0].Message))
		}
	}
	return doomed, nil
}

func (s *S3) abort(ctx context.Context, c S3API, bucket string, rules []s3proxy.LifecycleRule, now time.Time) ([]string, error) {
	var aborted []string
	in := &sdks3.ListMultipartUploadsInput{Bucket: aws.String(bucket)}
	for {
		out, err := c.ListMultipartUploads(ctx, in)
		if err != nil {
			return aborted, err
		}
		for _, u := range out.Uploads {
			key := aws.ToString(u.Key)
			for _, r := range rules {
				sel := r.Selector()
				// Tag filters do not apply to uploads (S3 rejects them
				// with AbortIncompleteMultipartUpload).
				if len(sel.Tags) > 0 || !strings.HasPrefix(key, sel.Prefix) {
					continue
				}
				age := time.Duration(r.AbortIncompleteMultipartUpload.DaysAfterInitiation) * 24 * time.Hour
				if now.Sub(aws.ToTime(u.Initiated)) < age {
					continue
				}
				if _, err := c.AbortMultipartUpload(ctx, &sdks3.AbortMultipartUploadInput{
					Bucket: aws.String(bucket), Key: u.Key, UploadId: u.UploadId}); err != nil {
					return aborted, err
				}
				aborted = append(aborted, key)
				break
			}
		}
		if !aws.ToBool(out.IsTruncated) {
			return aborted, nil
		}
		in.KeyMarker, in.UploadIdMarker = out.NextKeyMarker, out.NextUploadIdMarker
	}
}
