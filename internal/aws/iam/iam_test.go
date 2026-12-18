package iam_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"net/url"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkiam "github.com/aws/aws-sdk-go-v2/service/iam"
	"github.com/aws/aws-sdk-go-v2/service/iam/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/aws/iam"
	"github.com/jlvoiseux/cotton_cloud/internal/awstest"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

const trust = `{"Version":"2012-10-17","Statement":[{"Effect":"Allow","Principal":{"Service":"eks.amazonaws.com"},"Action":"sts:AssumeRole"}]}`

func setup(t *testing.T) *sdkiam.Client {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	f := aws.NewFacade(id)
	f.AddQuery(iam.New(id, st))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return sdkiam.NewFromConfig(awstest.Config(t, srv))
}

func code(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func TestRoleLifecycle(t *testing.T) {
	c := setup(t)
	ctx := context.Background()
	out, err := c.CreateRole(ctx, &sdkiam.CreateRoleInput{
		RoleName:                 sdkaws.String("eks-cluster"),
		AssumeRolePolicyDocument: sdkaws.String(trust),
		Tags:                     []types.Tag{{Key: sdkaws.String("env"), Value: sdkaws.String("dev")}},
	})
	if err != nil {
		t.Fatalf("CreateRole: %v", err)
	}
	if *out.Role.Arn != "arn:aws:iam::123456789012:role/eks-cluster" {
		t.Errorf("arn = %s", *out.Role.Arn)
	}
	if doc, _ := url.QueryUnescape(*out.Role.AssumeRolePolicyDocument); doc != trust {
		t.Errorf("trust policy round trip = %s", doc)
	}
	if _, err := c.CreateRole(ctx, &sdkiam.CreateRoleInput{RoleName: sdkaws.String("eks-cluster"), AssumeRolePolicyDocument: sdkaws.String(trust)}); code(err) != "EntityAlreadyExists" {
		t.Errorf("duplicate: %v", err)
	}

	policy := "arn:aws:iam::aws:policy/AmazonEKSClusterPolicy"
	if _, err := c.AttachRolePolicy(ctx, &sdkiam.AttachRolePolicyInput{RoleName: sdkaws.String("eks-cluster"), PolicyArn: &policy}); err != nil {
		t.Fatal(err)
	}
	attached, err := c.ListAttachedRolePolicies(ctx, &sdkiam.ListAttachedRolePoliciesInput{RoleName: sdkaws.String("eks-cluster")})
	if err != nil || len(attached.AttachedPolicies) != 1 || *attached.AttachedPolicies[0].PolicyName != "AmazonEKSClusterPolicy" {
		t.Errorf("attached = %+v, %v", attached, err)
	}
	if _, err := c.DeleteRole(ctx, &sdkiam.DeleteRoleInput{RoleName: sdkaws.String("eks-cluster")}); code(err) != "DeleteConflict" {
		t.Errorf("delete with attached policy: %v", err)
	}
	c.DetachRolePolicy(ctx, &sdkiam.DetachRolePolicyInput{RoleName: sdkaws.String("eks-cluster"), PolicyArn: &policy})
	if _, err := c.DeleteRole(ctx, &sdkiam.DeleteRoleInput{RoleName: sdkaws.String("eks-cluster")}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.GetRole(ctx, &sdkiam.GetRoleInput{RoleName: sdkaws.String("eks-cluster")}); code(err) != "NoSuchEntity" {
		t.Errorf("GetRole after delete: %v", err)
	}
}
