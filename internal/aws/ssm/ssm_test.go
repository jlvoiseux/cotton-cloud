package ssm_test

import (
	"context"
	"errors"
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkssm "github.com/aws/aws-sdk-go-v2/service/ssm"
	"github.com/aws/aws-sdk-go-v2/service/ssm/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/ssm"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func setup(t *testing.T) *sdkssm.Client {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	f := aws.NewFacade()
	f.AddJSON(ssm.New(aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}, st))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return sdkssm.NewFromConfig(awstest.Config(t, srv))
}

func code(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}

func put(t *testing.T, c *sdkssm.Client, name, value string, typ types.ParameterType, overwrite bool) int64 {
	t.Helper()
	out, err := c.PutParameter(context.Background(), &sdkssm.PutParameterInput{
		Name: sdkaws.String(name), Value: sdkaws.String(value), Type: typ, Overwrite: sdkaws.Bool(overwrite)})
	if err != nil {
		t.Fatalf("put %s: %v", name, err)
	}
	return out.Version
}

func TestParameters(t *testing.T) {
	c := setup(t)
	ctx := context.Background()
	put(t, c, "/horde/dev/db-password", "s3cret", types.ParameterTypeSecureString, false)
	put(t, c, "/horde/dev/url", "http://horde", types.ParameterTypeString, false)
	put(t, c, "/horde/dev/nested/a", "x", types.ParameterTypeString, false)
	put(t, c, "/horde/prod/url", "http://prod", types.ParameterTypeString, false)

	if _, err := c.PutParameter(ctx, &sdkssm.PutParameterInput{Name: sdkaws.String("/horde/dev/url"), Value: sdkaws.String("y"), Type: types.ParameterTypeString}); code(err) != "ParameterAlreadyExists" {
		t.Errorf("put without overwrite: %v", err)
	}
	if v := put(t, c, "/horde/dev/url", "http://horde:13340", "", true); v != 2 {
		t.Errorf("version %d", v)
	}

	got, err := c.GetParameter(ctx, &sdkssm.GetParameterInput{Name: sdkaws.String("/horde/dev/db-password"), WithDecryption: sdkaws.Bool(true)})
	if err != nil || *got.Parameter.Value != "s3cret" || got.Parameter.Type != types.ParameterTypeSecureString {
		t.Fatalf("get: %+v %v", got, err)
	}
	if *got.Parameter.ARN != "arn:aws:ssm:us-east-1:123456789012:parameter/horde/dev/db-password" {
		t.Errorf("arn %s", *got.Parameter.ARN)
	}
	enc, _ := c.GetParameter(ctx, &sdkssm.GetParameterInput{Name: sdkaws.String("/horde/dev/db-password")})
	if *enc.Parameter.Value == "s3cret" {
		t.Error("secure string shown without decryption")
	}
	old, err := c.GetParameter(ctx, &sdkssm.GetParameterInput{Name: sdkaws.String("/horde/dev/url:1")})
	if err != nil || *old.Parameter.Value != "http://horde" {
		t.Errorf("version 1: %+v %v", old, err)
	}
	if _, err := c.GetParameter(ctx, &sdkssm.GetParameterInput{Name: sdkaws.String("/nope")}); code(err) != "ParameterNotFound" {
		t.Errorf("missing: %v", err)
	}

	byPath, err := c.GetParametersByPath(ctx, &sdkssm.GetParametersByPathInput{Path: sdkaws.String("/horde/dev")})
	if err != nil || len(byPath.Parameters) != 2 {
		t.Errorf("by path: %+v %v", byPath, err)
	}
	var all []types.Parameter
	pg := sdkssm.NewGetParametersByPathPaginator(c, &sdkssm.GetParametersByPathInput{Path: sdkaws.String("/horde"), Recursive: sdkaws.Bool(true), MaxResults: sdkaws.Int32(2)})
	for pg.HasMorePages() {
		out, err := pg.NextPage(ctx)
		if err != nil {
			t.Fatal(err)
		}
		all = append(all, out.Parameters...)
	}
	if len(all) != 4 {
		t.Errorf("recursive, paged: %d", len(all))
	}

	many, _ := c.GetParameters(ctx, &sdkssm.GetParametersInput{Names: []string{"/horde/dev/url", "/nope"}})
	if len(many.Parameters) != 1 || len(many.InvalidParameters) != 1 {
		t.Errorf("get parameters %+v", many)
	}

	desc, err := c.DescribeParameters(ctx, &sdkssm.DescribeParametersInput{ParameterFilters: []types.ParameterStringFilter{
		{Key: sdkaws.String("Name"), Option: sdkaws.String("Equals"), Values: []string{"/horde/dev/url"}}}})
	if err != nil || len(desc.Parameters) != 1 || desc.Parameters[0].Version != 2 {
		t.Errorf("describe %+v %v", desc, err)
	}

	if _, err := c.AddTagsToResource(ctx, &sdkssm.AddTagsToResourceInput{ResourceType: types.ResourceTypeForTaggingParameter,
		ResourceId: sdkaws.String("/horde/dev/url"), Tags: []types.Tag{{Key: sdkaws.String("env"), Value: sdkaws.String("dev")}}}); err != nil {
		t.Fatal(err)
	}
	tags, _ := c.ListTagsForResource(ctx, &sdkssm.ListTagsForResourceInput{ResourceType: types.ResourceTypeForTaggingParameter, ResourceId: sdkaws.String("/horde/dev/url")})
	if len(tags.TagList) != 1 || *tags.TagList[0].Value != "dev" {
		t.Errorf("tags %+v", tags.TagList)
	}

	if _, err := c.DeleteParameter(ctx, &sdkssm.DeleteParameterInput{Name: sdkaws.String("/horde/dev/url")}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.DeleteParameter(ctx, &sdkssm.DeleteParameterInput{Name: sdkaws.String("/horde/dev/url")}); code(err) != "ParameterNotFound" {
		t.Errorf("delete twice: %v", err)
	}
	for _, bad := range []string{"horde/x", "/aws/x", "/a//b"} {
		if _, err := c.PutParameter(ctx, &sdkssm.PutParameterInput{Name: sdkaws.String(bad), Value: sdkaws.String("v"), Type: types.ParameterTypeString}); code(err) != "ValidationException" {
			t.Errorf("name %q: %v", bad, err)
		}
	}
}

// The Terraform provider sends an empty AllowedPattern on every put.
func TestEmptyAllowedPattern(t *testing.T) {
	c, ctx := setup(t), context.Background()
	if _, err := c.PutParameter(ctx, &sdkssm.PutParameterInput{Name: sdkaws.String("/p/empty"), Value: sdkaws.String("v"),
		Type: types.ParameterTypeString, AllowedPattern: sdkaws.String("")}); err != nil {
		t.Fatalf("empty AllowedPattern: %v", err)
	}
	if _, err := c.PutParameter(ctx, &sdkssm.PutParameterInput{Name: sdkaws.String("/p/pattern"), Value: sdkaws.String("v"),
		Type: types.ParameterTypeString, AllowedPattern: sdkaws.String("^v$")}); code(err) != "CottonCloudNotImplemented" {
		t.Fatalf("AllowedPattern: %v", err)
	}
}

func TestARNsPagesAndFilters(t *testing.T) {
	c := setup(t)
	ctx := context.Background()
	put(t, c, "/horde/url", "v1", types.ParameterTypeString, false)
	put(t, c, "/horde/url", "v2", "", true)
	put(t, c, "plain", "p", types.ParameterTypeString, false)
	const prefix = "arn:aws:ssm:us-east-1:123456789012:parameter/"
	for name, want := range map[string]string{prefix + "horde/url": "v2", prefix + "horde/url:1": "v1", prefix + "plain": "p", "/horde/url:1": "v1"} {
		if got, err := c.GetParameter(ctx, &sdkssm.GetParameterInput{Name: sdkaws.String(name)}); err != nil || *got.Parameter.Value != want {
			t.Errorf("get %s: %+v %v, want %s", name, got, err, want)
		}
	}
	if _, err := c.DescribeParameters(ctx, &sdkssm.DescribeParametersInput{NextToken: sdkaws.String("-5")}); err != nil {
		t.Errorf("negative token: %v", err)
	}
	_, err := c.DescribeParameters(ctx, &sdkssm.DescribeParametersInput{ParameterFilters: []types.ParameterStringFilter{
		{Key: sdkaws.String("Name"), Option: sdkaws.String("Contains"), Values: []string{"horde"}}}})
	if code(err) != aws.NotImplementedCode {
		t.Errorf("unknown filter option: %v", err)
	}
}
