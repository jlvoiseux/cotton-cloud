package sts_test

import (
	"context"
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdksts "github.com/aws/aws-sdk-go-v2/service/sts"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/aws/sts"
	"github.com/jlvoiseux/cotton_cloud/internal/awstest"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

func TestAssumedRoleIdentity(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	f := aws.NewFacade()
	f.AddQuery(sts.New(aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}, st))
	srv := httptest.NewServer(f)
	defer srv.Close()
	cfg := awstest.Config(t, srv)
	ctx := context.Background()

	me, err := sdksts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sdksts.GetCallerIdentityInput{})
	if err != nil || *me.Arn != "arn:aws:iam::123456789012:root" {
		t.Fatalf("root identity %+v %v", me, err)
	}
	out, err := sdksts.NewFromConfig(cfg).AssumeRole(ctx, &sdksts.AssumeRoleInput{
		RoleArn: sdkaws.String("arn:aws:iam::123456789012:role/horde"), RoleSessionName: sdkaws.String("ci")})
	if err != nil {
		t.Fatal(err)
	}
	c := out.Credentials
	cfg.Credentials = credentials.NewStaticCredentialsProvider(*c.AccessKeyId, *c.SecretAccessKey, *c.SessionToken)
	me, err = sdksts.NewFromConfig(cfg).GetCallerIdentity(ctx, &sdksts.GetCallerIdentityInput{})
	if err != nil || *me.Arn != "arn:aws:sts::123456789012:assumed-role/horde/ci" {
		t.Errorf("assumed identity %+v %v", me, err)
	}
	if _, err := sdksts.NewFromConfig(awstest.Config(t, srv)).AssumeRole(ctx, &sdksts.AssumeRoleInput{
		RoleArn: sdkaws.String("horde"), RoleSessionName: sdkaws.String("ci")}); err == nil {
		t.Error("bad role ARN accepted")
	}
}
