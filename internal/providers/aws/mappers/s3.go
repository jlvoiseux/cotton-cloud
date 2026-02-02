package mappers

import (
	"encoding/xml"
	"fmt"
	"io"
	"net/http"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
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
		return m.listObjectsV2(bucket, store)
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

	// Return nil = 200 with no body (S3 CreateBucket returns Location header)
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
	XMLName               xml.Name `xml:"ListBucketResult"`
	Xmlns                 string   `xml:"xmlns,attr"`
	Name                  string   `xml:"Name"`
	Prefix                string   `xml:"Prefix"`
	MaxKeys               int      `xml:"MaxKeys"`
	IsTruncated           bool     `xml:"IsTruncated"`
	KeyCount              int      `xml:"KeyCount"`
}

func (m *S3Mapper) listObjectsV2(bucket string, store *core.Store) (any, error) {
	if _, err := m.resolveByName(bucket, store); err != nil {
		return nil, err
	}
	return &ListBucketResult{
		Xmlns:       "http://s3.amazonaws.com/doc/2006-03-01/",
		Name:        bucket,
		MaxKeys:     1000,
		IsTruncated: false,
		KeyCount:    0,
	}, nil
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
