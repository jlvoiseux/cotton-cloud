package aws

import (
	"context"
	"fmt"
)

// Identity is the single account and region Cotton Cloud pretends to be.
type Identity struct {
	AccountID string
	Region    string
	Partition string
}

// ARN builds a regional ARN: arn:aws:<service>:<region>:<account>:<resource>.
func (i Identity) ARN(service, resource string) string {
	return fmt.Sprintf("arn:%s:%s:%s:%s:%s", i.Partition, service, i.Region, i.AccountID, resource)
}

// GlobalARN builds an ARN without a region, as IAM uses.
func (i Identity) GlobalARN(service, resource string) string {
	return fmt.Sprintf("arn:%s:%s::%s:%s", i.Partition, service, i.AccountID, resource)
}

type accessKeyKey struct{}

// WithAccessKey records the access key a request was signed with.
func WithAccessKey(ctx context.Context, key string) context.Context {
	return context.WithValue(ctx, accessKeyKey{}, key)
}

// AccessKey is the access key the request was signed with, "" if unsigned.
func AccessKey(ctx context.Context) string {
	k, _ := ctx.Value(accessKeyKey{}).(string)
	return k
}
