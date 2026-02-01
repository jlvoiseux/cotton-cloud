package mappers

import (
	"testing"
)

func TestS3BucketLifecycle(t *testing.T) {
	m := NewS3Mapper()
	store := newTestStore()
	id := testIdentity()

	// Create bucket
	result, err := m.Handle("CreateBucket", map[string]any{
		"Bucket": "my-bucket",
	}, store, id)
	if err != nil {
		t.Fatalf("CreateBucket error: %v", err)
	}
	if result != nil {
		t.Error("CreateBucket should return nil")
	}

	// Head bucket (exists)
	result, err = m.Handle("HeadBucket", map[string]any{
		"Bucket": "my-bucket",
	}, store, id)
	if err != nil {
		t.Fatalf("HeadBucket error: %v", err)
	}
	if result != nil {
		t.Error("HeadBucket should return nil")
	}

	// Head non-existent bucket
	_, err = m.Handle("HeadBucket", map[string]any{
		"Bucket": "no-such-bucket",
	}, store, id)
	if err == nil {
		t.Fatal("HeadBucket should error for non-existent bucket")
	}
	s3Err, ok := err.(*S3Error)
	if !ok {
		t.Fatalf("expected S3Error, got %T", err)
	}
	if s3Err.Code != "NoSuchBucket" {
		t.Errorf("error code = %q", s3Err.Code)
	}

	// Delete bucket
	_, err = m.Handle("DeleteBucket", map[string]any{
		"Bucket": "my-bucket",
	}, store, id)
	if err != nil {
		t.Fatalf("DeleteBucket error: %v", err)
	}
}

func TestS3BucketSubResources(t *testing.T) {
	m := NewS3Mapper()
	store := newTestStore()
	id := testIdentity()

	// Create bucket first
	m.Handle("CreateBucket", map[string]any{"Bucket": "test-bucket"}, store, id)

	// GetBucketLocation
	locResult, err := m.Handle("GetBucketLocation", map[string]any{"Bucket": "test-bucket"}, store, id)
	if err != nil {
		t.Fatalf("GetBucketLocation error: %v", err)
	}
	loc := locResult.(*LocationConstraint)
	if loc.Value != "us-east-1" {
		t.Errorf("location = %q", loc.Value)
	}

	// GetBucketAcl
	aclResult, err := m.Handle("GetBucketAcl", map[string]any{"Bucket": "test-bucket"}, store, id)
	if err != nil {
		t.Fatalf("GetBucketAcl error: %v", err)
	}
	acp := aclResult.(*AccessControlPolicy)
	if len(acp.AccessControlList.Grants) != 1 {
		t.Errorf("expected 1 grant, got %d", len(acp.AccessControlList.Grants))
	}
	if acp.AccessControlList.Grants[0].Permission != "FULL_CONTROL" {
		t.Error("expected FULL_CONTROL")
	}

	// GetBucketPolicy → 404
	_, err = m.Handle("GetBucketPolicy", map[string]any{"Bucket": "test-bucket"}, store, id)
	assertS3Error(t, err, "NoSuchBucketPolicy", 404)

	// GetBucketVersioning → empty XML
	verResult, err := m.Handle("GetBucketVersioning", map[string]any{"Bucket": "test-bucket"}, store, id)
	if err != nil {
		t.Fatalf("GetBucketVersioning error: %v", err)
	}
	if _, ok := verResult.(*VersioningConfiguration); !ok {
		t.Errorf("expected VersioningConfiguration, got %T", verResult)
	}

	// GetBucketCors → 404
	_, err = m.Handle("GetBucketCors", map[string]any{"Bucket": "test-bucket"}, store, id)
	assertS3Error(t, err, "NoSuchCORSConfiguration", 404)

	// GetBucketLifecycle → 404
	_, err = m.Handle("GetBucketLifecycle", map[string]any{"Bucket": "test-bucket"}, store, id)
	assertS3Error(t, err, "NoSuchLifecycleConfiguration", 404)

	// GetBucketLogging → empty XML
	logResult, err := m.Handle("GetBucketLogging", map[string]any{"Bucket": "test-bucket"}, store, id)
	if err != nil {
		t.Fatalf("GetBucketLogging error: %v", err)
	}
	if _, ok := logResult.(*BucketLoggingStatus); !ok {
		t.Errorf("expected BucketLoggingStatus, got %T", logResult)
	}

	// GetBucketReplication → 404
	_, err = m.Handle("GetBucketReplication", map[string]any{"Bucket": "test-bucket"}, store, id)
	assertS3Error(t, err, "ReplicationConfigurationNotFoundError", 404)

	// GetBucketEncryption → 404
	_, err = m.Handle("GetBucketEncryption", map[string]any{"Bucket": "test-bucket"}, store, id)
	assertS3Error(t, err, "ServerSideEncryptionConfigurationNotFoundError", 404)

	// GetBucketTagging → 404 (no tags yet)
	_, err = m.Handle("GetBucketTagging", map[string]any{"Bucket": "test-bucket"}, store, id)
	assertS3Error(t, err, "NoSuchTagSet", 404)

	// GetBucketRequestPayment → BucketOwner
	rpResult, err := m.Handle("GetBucketRequestPayment", map[string]any{"Bucket": "test-bucket"}, store, id)
	if err != nil {
		t.Fatalf("GetBucketRequestPayment error: %v", err)
	}
	rp := rpResult.(*RequestPaymentConfiguration)
	if rp.Payer != "BucketOwner" {
		t.Errorf("payer = %q", rp.Payer)
	}

	// GetBucketAccelerate → empty XML
	accResult, err := m.Handle("GetBucketAccelerate", map[string]any{"Bucket": "test-bucket"}, store, id)
	if err != nil {
		t.Fatalf("GetBucketAccelerate error: %v", err)
	}
	if _, ok := accResult.(*AccelerateConfiguration); !ok {
		t.Errorf("expected AccelerateConfiguration, got %T", accResult)
	}

	// GetBucketObjectLock → 404
	_, err = m.Handle("GetBucketObjectLock", map[string]any{"Bucket": "test-bucket"}, store, id)
	assertS3Error(t, err, "ObjectLockConfigurationNotFoundError", 404)
}

func assertS3Error(t *testing.T, err error, expectedCode string, expectedStatus int) {
	t.Helper()
	if err == nil {
		t.Fatalf("expected S3Error with code %q", expectedCode)
	}
	s3Err, ok := err.(*S3Error)
	if !ok {
		t.Fatalf("expected S3Error, got %T: %v", err, err)
	}
	if s3Err.Code != expectedCode {
		t.Errorf("error code = %q, want %q", s3Err.Code, expectedCode)
	}
	if s3Err.StatusCode != expectedStatus {
		t.Errorf("status = %d, want %d", s3Err.StatusCode, expectedStatus)
	}
}
