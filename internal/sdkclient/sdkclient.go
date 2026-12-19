// Package sdkclient builds AWS SDK clients for a running Cotton Cloud,
// which accepts any credentials.
package sdkclient

import (
	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"
)

// Config sends every service to endpoint, with static credentials.
func Config(region, endpoint string) sdkaws.Config {
	return sdkaws.Config{
		Region:       region,
		Credentials:  credentials.NewStaticCredentialsProvider("cotton", "cotton", ""),
		BaseEndpoint: sdkaws.String(endpoint),
	}
}

// S3 is an S3 client for endpoint, path-style: bucket hostnames do not
// resolve locally.
func S3(region, endpoint string) *sdks3.Client {
	return sdks3.NewFromConfig(Config(region, endpoint), func(o *sdks3.Options) { o.UsePathStyle = true })
}
