// Package sts serves the one STS operation the AWS provider needs.
package sts

import (
	"context"
	"encoding/xml"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
)

func New(id aws.Identity) *aws.QueryService {
	return &aws.QueryService{
		Name:      "sts",
		Namespace: "https://sts.amazonaws.com/doc/2011-06-15/",
		Actions: map[string]aws.Action{
			"GetCallerIdentity": func(ctx context.Context, p aws.Params) (any, error) {
				return &getCallerIdentityResult{
					Account: id.AccountID,
					Arn:     id.GlobalARN("iam", "root"),
					UserID:  id.AccountID,
				}, nil
			},
		},
	}
}

type getCallerIdentityResult struct {
	XMLName xml.Name `xml:"GetCallerIdentityResult"`
	Account string   `xml:"Account"`
	Arn     string   `xml:"Arn"`
	UserID  string   `xml:"UserId"`
}
