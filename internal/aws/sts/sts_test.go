package sts_test

import (
	"context"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/credentials"
	sdksts "github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/sts"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
)

func TestAssumedRoleIdentity(t *testing.T) {
	f := aws.NewFacade()
	f.AddQuery(sts.New(aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}))
	srv := httptest.NewServer(f)
	defer srv.Close()
	cfg := awstest.Config(t, srv)
	ctx := context.Background()

	me, err := sdksts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sdksts.GetCallerIdentityInput{})
	if err != nil || *me.Arn != "arn:aws:iam::123456789012:root" {
		t.Fatalf("root identity %+v %v", me, err)
	}
	c := sts.Issue("arn:aws:iam::123456789012:role/horde", "ci", "test", time.Hour)
	cfg.Credentials = credentials.NewStaticCredentialsProvider(c.AccessKeyID, c.SecretAccessKey, c.SessionToken)
	me, err = sdksts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sdksts.GetCallerIdentityInput{})
	if err != nil || *me.Arn != "arn:aws:sts::123456789012:assumed-role/horde/ci" {
		t.Errorf("assumed identity %+v %v", me, err)
	}
	expired := sts.Issue("arn:aws:iam::123456789012:role/horde", "old", "test", -time.Minute)
	if _, ok := sts.Lookup(expired.AccessKeyID); ok {
		t.Error("expired session found")
	}
}
