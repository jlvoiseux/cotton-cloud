package aws_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/service/ec2"
	"github.com/aws/aws-sdk-go-v2/service/ecr"
	"github.com/aws/aws-sdk-go-v2/service/eks"
	"github.com/aws/aws-sdk-go-v2/service/sts"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	stssvc "github.com/jlvoiseux/cotton-cloud/internal/aws/sts"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

var testID = aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}

func newFacade(t *testing.T) (*aws.Facade, *httptest.Server) {
	f := aws.NewFacade()
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	f.AddQuery(stssvc.New(testID))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return f, srv
}

func requireCode(t *testing.T, err error, code, mentions string) {
	t.Helper()
	var apiErr smithy.APIError
	if !errors.As(err, &apiErr) {
		t.Fatalf("err = %v, want an API error", err)
	}
	if apiErr.ErrorCode() != code {
		t.Errorf("code = %q, want %q (message %q)", apiErr.ErrorCode(), code, apiErr.ErrorMessage())
	}
	if mentions != "" && !strings.Contains(apiErr.ErrorMessage(), mentions) {
		t.Errorf("message %q does not mention %q", apiErr.ErrorMessage(), mentions)
	}
}

func TestGetCallerIdentity(t *testing.T) {
	_, srv := newFacade(t)
	out, err := sts.NewFromConfig(awstest.Config(t, srv)).GetCallerIdentity(context.Background(), &sts.GetCallerIdentityInput{})
	if err != nil {
		t.Fatalf("GetCallerIdentity: %v", err)
	}
	if *out.Account != "123456789012" || *out.Arn != "arn:aws:iam::123456789012:root" {
		t.Errorf("got account %s arn %s", *out.Account, *out.Arn)
	}
}

// A web page can make the browser send a GET to the API: it changes nothing.
func TestQueryWritesNeedPOST(t *testing.T) {
	f, srv := newFacade(t)
	var called []string
	action := func(name string) aws.Action {
		return func(context.Context, aws.Params) (any, error) { called = append(called, name); return nil, nil }
	}
	f.AddQuery(&aws.QueryService{Name: "ec2", EC2Style: true, Actions: map[string]aws.Action{
		"DescribeVpcs": action("DescribeVpcs"), "DeleteVpc": action("DeleteVpc")}})
	for op, want := range map[string]int{"DescribeVpcs": http.StatusOK, "DeleteVpc": http.StatusMethodNotAllowed} {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+"/?Version=2016-11-15&Action="+op, nil)
		req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/ec2/aws4_request, SignedHeaders=host, Signature=x")
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		res.Body.Close()
		if res.StatusCode != want {
			t.Errorf("GET %s: %s, want %d", op, res.Status, want)
		}
	}
	if len(called) != 1 || called[0] != "DescribeVpcs" {
		t.Errorf("called %v", called)
	}
}

func TestUnknownQueryActionIsNotImplemented(t *testing.T) {
	f, srv := newFacade(t)
	f.AddQuery(&aws.QueryService{Name: "ec2", EC2Style: true, Actions: map[string]aws.Action{}})
	_, err := ec2.NewFromConfig(awstest.Config(t, srv)).RunInstances(context.Background(), &ec2.RunInstancesInput{MinCount: new(int32), MaxCount: new(int32)})
	requireCode(t, err, aws.NotImplementedCode, "ec2:RunInstances")
}

func TestUnknownServiceIsNotImplemented(t *testing.T) {
	_, srv := newFacade(t)
	cfg := awstest.Config(t, srv)

	_, err := ec2.NewFromConfig(cfg).DescribeVpcs(context.Background(), &ec2.DescribeVpcsInput{})
	requireCode(t, err, aws.NotImplementedCode, "ec2:DescribeVpcs")

	_, err = ecr.NewFromConfig(cfg).DescribeRepositories(context.Background(), &ecr.DescribeRepositoriesInput{})
	requireCode(t, err, aws.NotImplementedCode, "ecr:DescribeRepositories")

	_, err = eks.NewFromConfig(cfg).ListClusters(context.Background(), &eks.ListClustersInput{})
	requireCode(t, err, aws.NotImplementedCode, "GET /clusters")
}

func TestServiceErrorsAreMapped(t *testing.T) {
	f, srv := newFacade(t)
	f.AddQuery(&aws.QueryService{Name: "ec2", EC2Style: true,
		Codes: aws.ErrorCodes{NotFound: "InvalidVpcID.NotFound"},
		Actions: map[string]aws.Action{
			"DescribeVpcs": func(ctx context.Context, p aws.Params) (any, error) {
				return nil, &apierr.NotFoundError{Kind: "vpc", ID: "vpc-404"}
			},
			"DeleteVpc": func(ctx context.Context, p aws.Params) (any, error) {
				return nil, &aws.Error{Code: "DependencyViolation", Message: "has subnets", Status: http.StatusBadRequest}
			},
		}})
	client := ec2.NewFromConfig(awstest.Config(t, srv))
	_, err := client.DescribeVpcs(context.Background(), &ec2.DescribeVpcsInput{})
	requireCode(t, err, "InvalidVpcID.NotFound", "vpc-404")
	_, err = client.DeleteVpc(context.Background(), &ec2.DeleteVpcInput{VpcId: new(string)})
	requireCode(t, err, "DependencyViolation", "subnets")
}

func TestS3RequestsPointToTheStore(t *testing.T) {
	f, srv := newFacade(t)
	f.S3Endpoint = "http://localhost:4567"
	req, _ := http.NewRequest("GET", srv.URL+"/bucket", nil)
	req.Header.Set("Authorization", "AWS4-HMAC-SHA256 Credential=test/20260101/us-east-1/s3/aws4_request, SignedHeaders=host, Signature=x")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusNotImplemented {
		t.Errorf("status = %d, want 501", resp.StatusCode)
	}
}

func TestInternalRoutesBypassAWSRouting(t *testing.T) {
	f, srv := newFacade(t)
	f.HandleInternal("GET /_cotton/health", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write([]byte("ok"))
	}))
	resp, err := http.Get(srv.URL + "/_cotton/health")
	if err != nil || resp.StatusCode != 200 {
		t.Fatalf("health: %v %v", resp, err)
	}
}

// Operations of a service run one at a time; one that panics must not
// leave the service blocked.
func TestPanickingActionReleasesTheService(t *testing.T) {
	f, srv := newFacade(t)
	f.AddQuery(&aws.QueryService{Name: "ec2", EC2Style: true,
		Actions: map[string]aws.Action{
			"DeleteVpc": func(ctx context.Context, p aws.Params) (any, error) { panic("boom") },
			"DescribeVpcs": func(ctx context.Context, p aws.Params) (any, error) {
				return nil, &aws.Error{Code: "Answered", Message: "still serving", Status: http.StatusBadRequest}
			},
		}})
	cfg := awstest.Config(t, srv)
	cfg.RetryMaxAttempts = 1
	client := ec2.NewFromConfig(cfg)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client.DeleteVpc(ctx, &ec2.DeleteVpcInput{VpcId: new(string)})
	_, err := client.DescribeVpcs(ctx, &ec2.DescribeVpcsInput{})
	requireCode(t, err, "Answered", "")
}
