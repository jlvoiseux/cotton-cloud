package ecr_test

import (
	"context"
	"encoding/base64"
	"errors"
	"net/http/httptest"
	"sort"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkecr "github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/ecr/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/ecr"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/registry"
	"github.com/jlvoiseux/cotton-cloud/internal/registry/registrytest"
	"github.com/jlvoiseux/cotton-cloud/internal/retention"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func setup(t *testing.T) (*sdkecr.Client, *registrytest.Fake) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	fake := registrytest.NewFake()
	regSrv := httptest.NewServer(fake)
	t.Cleanup(regSrv.Close)
	id := aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}
	f := aws.NewFacade()
	f.AddJSON(ecr.New(id, st, registry.New(func() string { return regSrv.URL }), func() string { return "127.0.0.1:4568" }))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return sdkecr.NewFromConfig(awstest.Config(t, srv)), fake
}

func code(err error) string {
	var apiErr smithy.APIError
	if errors.As(err, &apiErr) {
		return apiErr.ErrorCode()
	}
	return ""
}

func TestRepositoryLifecycle(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	out, err := c.CreateRepository(ctx, &sdkecr.CreateRepositoryInput{
		RepositoryName:             sdkaws.String("game/server"),
		ImageTagMutability:         types.ImageTagMutabilityImmutable,
		ImageScanningConfiguration: &types.ImageScanningConfiguration{ScanOnPush: true},
		Tags:                       []types.Tag{{Key: sdkaws.String("env"), Value: sdkaws.String("dev")}},
	})
	if err != nil {
		t.Fatal(err)
	}
	r := out.Repository
	if *r.RepositoryUri != "127.0.0.1:4568/game/server" || *r.RepositoryArn != "arn:aws:ecr:us-east-1:123456789012:repository/game/server" ||
		r.ImageTagMutability != types.ImageTagMutabilityImmutable || !r.ImageScanningConfiguration.ScanOnPush {
		t.Errorf("created = %+v", r)
	}
	if _, err := c.CreateRepository(ctx, &sdkecr.CreateRepositoryInput{RepositoryName: sdkaws.String("game/server")}); code(err) != "RepositoryAlreadyExistsException" {
		t.Errorf("duplicate: %v", err)
	}
	if _, err := c.CreateRepository(ctx, &sdkecr.CreateRepositoryInput{RepositoryName: sdkaws.String("Bad_Name")}); code(err) != "InvalidParameterException" {
		t.Errorf("bad name: %v", err)
	}

	d, err := c.DescribeRepositories(ctx, &sdkecr.DescribeRepositoriesInput{RepositoryNames: []string{"game/server"}})
	if err != nil || len(d.Repositories) != 1 {
		t.Fatalf("describe = %v, %v", d, err)
	}
	if _, err := c.DescribeRepositories(ctx, &sdkecr.DescribeRepositoriesInput{RepositoryNames: []string{"missing"}}); code(err) != "RepositoryNotFoundException" {
		t.Errorf("missing: %v", err)
	}

	tags, err := c.ListTagsForResource(ctx, &sdkecr.ListTagsForResourceInput{ResourceArn: r.RepositoryArn})
	if err != nil || len(tags.Tags) != 1 || *tags.Tags[0].Value != "dev" {
		t.Errorf("tags = %+v, %v", tags, err)
	}
	c.TagResource(ctx, &sdkecr.TagResourceInput{ResourceArn: r.RepositoryArn, Tags: []types.Tag{{Key: sdkaws.String("team"), Value: sdkaws.String("build")}}})
	c.UntagResource(ctx, &sdkecr.UntagResourceInput{ResourceArn: r.RepositoryArn, TagKeys: []string{"env"}})
	tags, _ = c.ListTagsForResource(ctx, &sdkecr.ListTagsForResourceInput{ResourceArn: r.RepositoryArn})
	if len(tags.Tags) != 1 || *tags.Tags[0].Key != "team" {
		t.Errorf("tags after update = %+v", tags.Tags)
	}

	if _, err := c.GetLifecyclePolicy(ctx, &sdkecr.GetLifecyclePolicyInput{RepositoryName: sdkaws.String("game/server")}); code(err) != "LifecyclePolicyNotFoundException" {
		t.Errorf("no policy yet: %v", err)
	}
	empty := `{"rules":[]}`
	if _, err := c.PutLifecyclePolicy(ctx, &sdkecr.PutLifecyclePolicyInput{RepositoryName: sdkaws.String("game/server"), LifecyclePolicyText: &empty}); code(err) != "InvalidParameterException" {
		t.Errorf("empty policy: %v", err)
	}
	policy := `{"rules":[{"rulePriority":1,"selection":{"tagStatus":"any","countType":"imageCountMoreThan","countNumber":10},"action":{"type":"expire"}}]}`
	c.PutLifecyclePolicy(ctx, &sdkecr.PutLifecyclePolicyInput{RepositoryName: sdkaws.String("game/server"), LifecyclePolicyText: &policy})
	lp, err := c.GetLifecyclePolicy(ctx, &sdkecr.GetLifecyclePolicyInput{RepositoryName: sdkaws.String("game/server")})
	if err != nil || *lp.LifecyclePolicyText != policy {
		t.Errorf("policy = %+v, %v", lp, err)
	}

	tok, err := c.GetAuthorizationToken(ctx, &sdkecr.GetAuthorizationTokenInput{})
	if err != nil {
		t.Fatal(err)
	}
	creds, _ := base64.StdEncoding.DecodeString(*tok.AuthorizationData[0].AuthorizationToken)
	if string(creds[:4]) != "AWS:" || *tok.AuthorizationData[0].ProxyEndpoint != "http://127.0.0.1:4568" {
		t.Errorf("token = %s, %s", creds, *tok.AuthorizationData[0].ProxyEndpoint)
	}
}

func TestImages(t *testing.T) {
	c, fake := setup(t)
	ctx := context.Background()
	c.CreateRepository(ctx, &sdkecr.CreateRepositoryInput{RepositoryName: sdkaws.String("app")})
	fake.Push("app", "v1", "sha256:aaa")
	fake.Push("app", "latest", "sha256:aaa")
	fake.Push("app", "v0", "sha256:bbb")

	imgs, err := c.DescribeImages(ctx, &sdkecr.DescribeImagesInput{RepositoryName: sdkaws.String("app")})
	if err != nil || len(imgs.ImageDetails) != 2 {
		t.Fatalf("images = %+v, %v", imgs, err)
	}
	a := imgs.ImageDetails[0]
	sort.Strings(a.ImageTags)
	if *a.ImageDigest != "sha256:aaa" || len(a.ImageTags) != 2 || a.ImageTags[0] != "latest" || *a.ImageSizeInBytes != 1124 {
		t.Errorf("image = %+v", a)
	}
	one, err := c.DescribeImages(ctx, &sdkecr.DescribeImagesInput{RepositoryName: sdkaws.String("app"), ImageIds: []types.ImageIdentifier{{ImageTag: sdkaws.String("v0")}}})
	if err != nil || len(one.ImageDetails) != 1 || *one.ImageDetails[0].ImageDigest != "sha256:bbb" {
		t.Errorf("by tag = %+v, %v", one, err)
	}

	if _, err := c.DeleteRepository(ctx, &sdkecr.DeleteRepositoryInput{RepositoryName: sdkaws.String("app")}); code(err) != "RepositoryNotEmptyException" {
		t.Errorf("delete non-empty: %v", err)
	}
	del, err := c.BatchDeleteImage(ctx, &sdkecr.BatchDeleteImageInput{RepositoryName: sdkaws.String("app"),
		ImageIds: []types.ImageIdentifier{{ImageTag: sdkaws.String("v0")}, {ImageTag: sdkaws.String("nope")}}})
	if err != nil || len(del.ImageIds) != 1 || len(del.Failures) != 1 {
		t.Errorf("batch delete = %+v, %v", del, err)
	}
	// One of two tags: the registry could only delete both.
	del, err = c.BatchDeleteImage(ctx, &sdkecr.BatchDeleteImageInput{RepositoryName: sdkaws.String("app"),
		ImageIds: []types.ImageIdentifier{{ImageTag: sdkaws.String("v1")}}})
	if err != nil || len(del.ImageIds) != 0 || len(del.Failures) != 1 || len(fake.Tags("app")) != 2 {
		t.Errorf("delete one of two tags = %+v, %v; tags %v", del, err, fake.Tags("app"))
	}
	fake.Push("app", "v2", "sha256:ccc")
	fake.Push("app", "v2-again", "sha256:ccc")
	del, err = c.BatchDeleteImage(ctx, &sdkecr.BatchDeleteImageInput{RepositoryName: sdkaws.String("app"),
		ImageIds: []types.ImageIdentifier{{ImageTag: sdkaws.String("v2")}, {ImageTag: sdkaws.String("v2-again")}}})
	if err != nil || len(del.ImageIds) != 2 || len(del.Failures) != 0 {
		t.Errorf("delete every tag = %+v, %v", del, err)
	}
	if _, err := c.DeleteRepository(ctx, &sdkecr.DeleteRepositoryInput{RepositoryName: sdkaws.String("app"), Force: true}); err != nil {
		t.Fatalf("force delete: %v", err)
	}
	list, _ := c.ListImages(ctx, &sdkecr.ListImagesInput{RepositoryName: sdkaws.String("app")})
	if list != nil {
		t.Errorf("repository still listed: %+v", list)
	}
	if tags := fake.Tags("app"); len(tags) != 0 {
		t.Errorf("force delete left tags %v in the registry", tags)
	}
}

// Deleting images leaves their blobs for the registry's garbage
// collection; a forced delete goes on while the registry is down.
func TestDeleteMarksGC(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	fake := registrytest.NewFake()
	regSrv := httptest.NewServer(fake)
	defer regSrv.Close()
	endpoint := regSrv.URL
	f := aws.NewFacade()
	f.AddJSON(ecr.New(aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}, st,
		registry.New(func() string { return endpoint }), func() string { return "127.0.0.1:4568" }))
	srv := httptest.NewServer(f)
	defer srv.Close()
	c := sdkecr.NewFromConfig(awstest.Config(t, srv), func(o *sdkecr.Options) { o.RetryMaxAttempts = 1 })
	ctx := context.Background()
	pending := func() bool { _, err := st.Get(retention.KindGCPending, "registry"); return err == nil }

	c.CreateRepository(ctx, &sdkecr.CreateRepositoryInput{RepositoryName: sdkaws.String("app")})
	fake.Push("app", "v1", "sha256:aaa")
	if _, err := c.BatchDeleteImage(ctx, &sdkecr.BatchDeleteImageInput{RepositoryName: sdkaws.String("app"),
		ImageIds: []types.ImageIdentifier{{ImageTag: sdkaws.String("v1")}}}); err != nil || !pending() {
		t.Fatalf("batch delete: %v, pending %v", err, pending())
	}
	st.Remove(retention.KindGCPending, "registry")

	endpoint = ""
	if d, err := c.DescribeRepositories(ctx, &sdkecr.DescribeRepositoriesInput{}); err != nil || len(d.Repositories) != 1 {
		t.Errorf("describe while the registry is down: %+v, %v", d, err)
	}
	if _, err := c.DeleteRepository(ctx, &sdkecr.DeleteRepositoryInput{RepositoryName: sdkaws.String("app")}); code(err) != "ServerException" {
		t.Errorf("unforced delete while down: %v", err)
	}
	if _, err := c.DeleteRepository(ctx, &sdkecr.DeleteRepositoryInput{RepositoryName: sdkaws.String("app"), Force: true}); err != nil || !pending() {
		t.Errorf("forced delete while down: %v, pending %v", err, pending())
	}
}

func TestImmutable(t *testing.T) {
	st, _ := store.Open(":memory:")
	defer st.Close()
	f := aws.NewFacade()
	f.AddJSON(ecr.New(aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}, st, nil, func() string { return "h" }))
	srv := httptest.NewServer(f)
	defer srv.Close()
	c, ctx := sdkecr.NewFromConfig(awstest.Config(t, srv)), context.Background()
	if _, err := c.CreateRepository(ctx, &sdkecr.CreateRepositoryInput{RepositoryName: sdkaws.String("cos/api"), ImageTagMutability: "NEVER"}); code(err) != "InvalidParameterException" {
		t.Errorf("unknown mutability: %v", err)
	}
	if _, err := c.CreateRepository(ctx, &sdkecr.CreateRepositoryInput{RepositoryName: sdkaws.String("cos/api"), ImageTagMutability: types.ImageTagMutabilityImmutable}); err != nil {
		t.Fatal(err)
	}
	check := ecr.Immutable(st)
	if fixed, err := check("cos/api"); err != nil || !fixed {
		t.Errorf("immutable = %v, %v", fixed, err)
	}
	if fixed, err := check("unknown"); err != nil || fixed {
		t.Errorf("unknown repository = %v, %v", fixed, err)
	}
	c.PutImageTagMutability(ctx, &sdkecr.PutImageTagMutabilityInput{RepositoryName: sdkaws.String("cos/api"), ImageTagMutability: types.ImageTagMutabilityMutable})
	if fixed, _ := check("cos/api"); fixed {
		t.Error("still immutable after PutImageTagMutability")
	}
}
