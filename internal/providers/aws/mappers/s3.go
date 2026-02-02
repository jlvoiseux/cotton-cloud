package mappers

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
	"github.com/jlvoiseux/cotton_cloud/internal/runtime"
)

type S3Mapper struct{}

func NewS3Mapper() *S3Mapper {
	return &S3Mapper{}
}

// S3Error is a specific error for S3 that carries HTTP status and error code.
type S3Error struct {
	Code       string
	Message    string
	StatusCode int
}

func (e *S3Error) Error() string {
	return fmt.Sprintf("%s: %s", e.Code, e.Message)
}

func (m *S3Mapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}
	bucket, _ := params["Bucket"].(string)
	key, _ := params["Key"].(string)
	subResource, _ := params["SubResource"].(string)

	switch action {
	case "CreateBucket":
		return m.createBucket(bucket, store, id)
	case "HeadBucket":
		return m.headBucket(bucket, store)
	case "DeleteBucket":
		return m.deleteBucket(bucket, store)
	case "GetBucketLocation":
		return m.getBucketLocation(bucket, store, id)
	case "GetBucketAcl":
		return m.getBucketAcl(bucket, store, id)
	case "GetBucketPolicy":
		return m.getBucketPolicy(bucket, store)
	case "GetBucketVersioning":
		return m.getBucketVersioning(bucket, store)
	case "GetBucketCors":
		return m.getBucketCors(bucket, store)
	case "GetBucketLifecycle":
		return m.getBucketLifecycle(bucket, store)
	case "GetBucketLogging":
		return m.getBucketLogging(bucket, store)
	case "GetBucketReplication":
		return m.getBucketReplication(bucket, store)
	case "GetBucketEncryption":
		return m.getBucketEncryption(bucket, store)
	case "GetBucketTagging":
		return m.getBucketTagging(bucket, store)
	case "GetBucketRequestPayment":
		return m.getBucketRequestPayment(bucket, store)
	case "GetBucketAccelerate":
		return m.getBucketAccelerate(bucket, store)
	case "GetBucketObjectLock":
		return m.getBucketObjectLock(bucket, store)
	case "PutBucketAcl":
		return m.putBucketAcl(bucket, store)
	case "PutBucketTagging":
		return m.putBucketTagging(bucket, params, store)
	case "ListObjectsV2":
		return m.listObjectsV2(bucket, params, store)
	case "PutObject":
		return m.putObject(bucket, key, params, store)
	case "GetObject":
		return m.getObject(bucket, key, store)
	case "HeadObject":
		return m.headObject(bucket, key, params, store)
	case "DeleteObject":
		return m.deleteObject(bucket, key, store)
	default:
		_ = subResource
		return nil, &S3Error{Code: "NotImplemented", Message: "S3 action not implemented: " + action, StatusCode: 501}
	}
}

func (m *S3Mapper) resolveByName(bucket string, store *core.Store) (*core.Resource, error) {
	r, err := store.GetByName("bucket", bucket)
	if err != nil {
		return nil, &S3Error{Code: "NoSuchBucket", Message: "The specified bucket does not exist", StatusCode: 404}
	}
	return r, nil
}

func (m *S3Mapper) getStorage(store *core.Store) *runtime.StorageRuntime {
	if rt := store.Runtime(); rt != nil {
		if rm, ok := rt.(*runtime.RuntimeManager); ok {
			return rm.Storage
		}
	}
	return nil
}

func (m *S3Mapper) createBucket(bucket string, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	r, err := store.Create("bucket", bucket, map[string]any{
		"Name": bucket,
	})
	if err != nil {
		return nil, err
	}

	arn := id.S3ARN(bucket)
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", bucket)

	if sr := m.getStorage(store); sr != nil {
		sr.CreateBucket(bucket)
	}

	return nil, nil
}

func (m *S3Mapper) headBucket(bucket string, store *core.Store) (any, error) {
	_, err := m.resolveByName(bucket, store)
	if err != nil {
		return nil, err
	}
	// nil = 200 OK with no body
	return nil, nil
}

func (m *S3Mapper) deleteBucket(bucket string, store *core.Store) (any, error) {
	r, err := m.resolveByName(bucket, store)
	if err != nil {
		return nil, err
	}
	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}
	if sr := m.getStorage(store); sr != nil {
		sr.DeleteBucket(bucket)
	}
	return nil, nil
}

type LocationConstraint struct {
	XMLName xml.Name `xml:"LocationConstraint"`
	Value   string   `xml:",chardata"`
}

func (m *S3Mapper) getBucketLocation(bucket string, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return &LocationConstraint{Value: id.Region}, nil
}

type AccessControlPolicy struct {
	XMLName           xml.Name `xml:"AccessControlPolicy"`
	Owner             S3Owner  `xml:"Owner"`
	AccessControlList ACL      `xml:"AccessControlList"`
}

type S3Owner struct {
	ID          string `xml:"ID"`
	DisplayName string `xml:"DisplayName"`
}

type ACL struct {
	Grants []Grant `xml:"Grant"`
}

type Grant struct {
	Grantee    Grantee `xml:"Grantee"`
	Permission string  `xml:"Permission"`
}

type Grantee struct {
	Type        string `xml:"type,attr"`
	ID          string `xml:"ID,omitempty"`
	DisplayName string `xml:"DisplayName,omitempty"`
}

func (m *S3Mapper) getBucketAcl(bucket string, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return &AccessControlPolicy{
		Owner: S3Owner{ID: id.AccountID, DisplayName: "cotton_cloud"},
		AccessControlList: ACL{
			Grants: []Grant{
				{
					Grantee:    Grantee{Type: "CanonicalUser", ID: id.AccountID, DisplayName: "cotton_cloud"},
					Permission: "FULL_CONTROL",
				},
			},
		},
	}, nil
}

func (m *S3Mapper) getBucketPolicy(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return nil, &S3Error{Code: "NoSuchBucketPolicy", Message: "The bucket policy does not exist", StatusCode: 404}
}

type VersioningConfiguration struct {
	XMLName xml.Name `xml:"VersioningConfiguration"`
}

func (m *S3Mapper) getBucketVersioning(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return &VersioningConfiguration{}, nil
}

func (m *S3Mapper) getBucketCors(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return nil, &S3Error{Code: "NoSuchCORSConfiguration", Message: "The CORS configuration does not exist", StatusCode: 404}
}

func (m *S3Mapper) getBucketLifecycle(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return nil, &S3Error{Code: "NoSuchLifecycleConfiguration", Message: "The lifecycle configuration does not exist", StatusCode: 404}
}

type BucketLoggingStatus struct {
	XMLName xml.Name `xml:"BucketLoggingStatus"`
}

func (m *S3Mapper) getBucketLogging(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return &BucketLoggingStatus{}, nil
}

func (m *S3Mapper) getBucketReplication(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return nil, &S3Error{Code: "ReplicationConfigurationNotFoundError", Message: "The replication configuration was not found", StatusCode: 404}
}

func (m *S3Mapper) getBucketEncryption(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return nil, &S3Error{Code: "ServerSideEncryptionConfigurationNotFoundError", Message: "The server side encryption configuration was not found", StatusCode: 404}
}

type Tagging struct {
	XMLName xml.Name `xml:"Tagging"`
	TagSet  TagSet   `xml:"TagSet"`
}

type TagSet struct {
	Tags []S3Tag `xml:"Tag"`
}

type S3Tag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

func (m *S3Mapper) getBucketTagging(bucket string, store *core.Store) (any, error) {
	r, err := m.resolveByName(bucket, store)
	if err != nil {
		return nil, err
	}

	tags, _ := store.GetTags(r.URN)
	if len(tags) == 0 {
		return nil, &S3Error{Code: "NoSuchTagSet", Message: "The TagSet does not exist", StatusCode: 404}
	}

	var s3Tags []S3Tag
	for k, v := range tags {
		s3Tags = append(s3Tags, S3Tag{Key: k, Value: v})
	}
	return &Tagging{TagSet: TagSet{Tags: s3Tags}}, nil
}

type RequestPaymentConfiguration struct {
	XMLName xml.Name `xml:"RequestPaymentConfiguration"`
	Payer   string   `xml:"Payer"`
}

func (m *S3Mapper) getBucketRequestPayment(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return &RequestPaymentConfiguration{Payer: "BucketOwner"}, nil
}

type AccelerateConfiguration struct {
	XMLName xml.Name `xml:"AccelerateConfiguration"`
}

func (m *S3Mapper) getBucketAccelerate(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return &AccelerateConfiguration{}, nil
}

func (m *S3Mapper) getBucketObjectLock(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return nil, &S3Error{Code: "ObjectLockConfigurationNotFoundError", Message: "Object Lock configuration does not exist for this bucket", StatusCode: 404}
}

func (m *S3Mapper) putBucketAcl(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	// ACL is stored in spec, accept silently
	return nil, nil
}

type ListBucketResult struct {
	XMLName               xml.Name            `xml:"ListBucketResult"`
	Xmlns                 string              `xml:"xmlns,attr"`
	Name                  string              `xml:"Name"`
	Prefix                string              `xml:"Prefix"`
	Delimiter             string              `xml:"Delimiter,omitempty"`
	MaxKeys               int                 `xml:"MaxKeys"`
	IsTruncated           bool                `xml:"IsTruncated"`
	KeyCount              int                 `xml:"KeyCount"`
	Contents              []ListBucketContent `xml:"Contents,omitempty"`
	CommonPrefixes        []CommonPrefix      `xml:"CommonPrefixes,omitempty"`
}

type ListBucketContent struct {
	Key          string `xml:"Key"`
	Size         int    `xml:"Size"`
	StorageClass string `xml:"StorageClass"`
}

type CommonPrefix struct {
	Prefix string `xml:"Prefix"`
}

func (m *S3Mapper) listObjectsV2(bucket string, params map[string]any, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}

	prefix := ""
	delimiter := ""
	if req, ok := params["Request"].(*http.Request); ok {
		q := req.URL.Query()
		prefix = q.Get("prefix")
		delimiter = q.Get("delimiter")
	}

	result := &ListBucketResult{
		Xmlns:       "http://s3.amazonaws.com/doc/2006-03-01/",
		Name:        bucket,
		Prefix:      prefix,
		Delimiter:   delimiter,
		MaxKeys:     1000,
		IsTruncated: false,
	}

	if sr := m.getStorage(store); sr != nil {
		keys, prefixes := sr.ListObjectsV2(bucket, prefix, delimiter)
		for _, k := range keys {
			body, _, _ := sr.GetObject(bucket, k)
			result.Contents = append(result.Contents, ListBucketContent{
				Key:          k,
				Size:         len(body),
				StorageClass: "STANDARD",
			})
		}
		for _, p := range prefixes {
			result.CommonPrefixes = append(result.CommonPrefixes, CommonPrefix{Prefix: p})
		}
		result.KeyCount = len(keys)
	}

	return result, nil
}

type s3TaggingRequest struct {
	XMLName xml.Name `xml:"Tagging"`
	TagSet  struct {
		Tags []struct {
			Key   string `xml:"Key"`
			Value string `xml:"Value"`
		} `xml:"Tag"`
	} `xml:"TagSet"`
}

func (m *S3Mapper) putObject(bucket, key string, params map[string]any, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}

	sr := m.getStorage(store)
	if sr == nil {
		return nil, nil
	}

	var body []byte
	metadata := make(map[string]string)

	if req, ok := params["Request"].(*http.Request); ok && req.Body != nil {
		var err error
		body, err = io.ReadAll(req.Body)
		if err != nil {
			return nil, &S3Error{Code: "InternalError", Message: "failed to read request body", StatusCode: 500}
		}
		if ct := req.Header.Get("Content-Type"); ct != "" {
			metadata["Content-Type"] = ct
		}
	}

	if err := sr.PutObject(bucket, key, body, metadata); err != nil {
		return nil, &S3Error{Code: "InternalError", Message: err.Error(), StatusCode: 500}
	}

	return nil, nil
}

func (m *S3Mapper) getObject(bucket, key string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}

	sr := m.getStorage(store)
	if sr == nil {
		return nil, &S3Error{Code: "NoSuchKey", Message: "The specified key does not exist.", StatusCode: 404}
	}

	body, _, err := sr.GetObject(bucket, key)
	if err != nil {
		return nil, &S3Error{Code: "NoSuchKey", Message: "The specified key does not exist.", StatusCode: 404}
	}

	return body, nil
}

func (m *S3Mapper) headObject(bucket, key string, params map[string]any, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}

	sr := m.getStorage(store)
	if sr == nil {
		return nil, &S3Error{Code: "NoSuchKey", Message: "The specified key does not exist.", StatusCode: 404}
	}

	meta, err := sr.HeadObject(bucket, key)
	if err != nil {
		return nil, &S3Error{Code: "NoSuchKey", Message: "The specified key does not exist.", StatusCode: 404}
	}

	// HeadObject returns headers, not body. We return a special response.
	return &HeadObjectResponse{Metadata: meta}, nil
}

type HeadObjectResponse struct {
	Metadata map[string]string
}

func (m *S3Mapper) deleteObject(bucket, key string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}

	sr := m.getStorage(store)
	if sr == nil {
		return nil, nil
	}

	sr.DeleteObject(bucket, key)
	return nil, nil
}

func (m *S3Mapper) putBucketTagging(bucket string, params map[string]any, store *core.Store) (any, error) {
	r, err := m.resolveByName(bucket, store)
	if err != nil {
		return nil, err
	}

	// Parse XML body from the request
	if req, ok := params["Request"].(*http.Request); ok && req.Body != nil {
		body, err := io.ReadAll(req.Body)
		if err == nil && len(body) > 0 {
			var tagging s3TaggingRequest
			if err := xml.Unmarshal(body, &tagging); err == nil {
				tags := make(map[string]string)
				for _, t := range tagging.TagSet.Tags {
					tags[t.Key] = t.Value
				}
				store.SetTags(r.URN, tags)
			}
		}
	}

	return nil, nil
}
