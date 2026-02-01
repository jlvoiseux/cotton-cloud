package aws

import (
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type AWSIdentity = awsutil.AWSIdentity

func NewAWSIdentity(accountID, region string) *AWSIdentity {
	return awsutil.NewAWSIdentity(accountID, region)
}

func GenerateVpcID() string          { return awsutil.GenerateVpcID() }
func GenerateSubnetID() string       { return awsutil.GenerateSubnetID() }
func GenerateSGID() string           { return awsutil.GenerateSGID() }
func GenerateSGRuleID() string       { return awsutil.GenerateSGRuleID() }
func GenerateIGWID() string          { return awsutil.GenerateIGWID() }
func GenerateNATID() string          { return awsutil.GenerateNATID() }
func GenerateRTBID() string          { return awsutil.GenerateRTBID() }
func GenerateRTBAssocID() string     { return awsutil.GenerateRTBAssocID() }
func GenerateEIPAllocID() string     { return awsutil.GenerateEIPAllocID() }
func GenerateENIID() string          { return awsutil.GenerateENIID() }
func GenerateCIDRAssocID() string    { return awsutil.GenerateCIDRAssocID() }
func GenerateDHCPOptionsID() string  { return awsutil.GenerateDHCPOptionsID() }
func GenerateACLID() string          { return awsutil.GenerateACLID() }
