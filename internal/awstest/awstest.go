// Package awstest builds AWS SDK clients pointed at a test facade.
package awstest

import (
	"net/http/httptest"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
)

// Config returns an SDK config that sends every service to the test server,
// signed with dummy credentials, with retries off so errors surface at once.
func Config(t *testing.T, srv *httptest.Server) sdkaws.Config {
	t.Helper()
	return sdkaws.Config{
		Region:       "us-east-1",
		Credentials:  credentials.NewStaticCredentialsProvider("test", "test", ""),
		BaseEndpoint: sdkaws.String(srv.URL),
		Retryer:      func() sdkaws.Retryer { return sdkaws.NopRetryer{} },
	}
}
