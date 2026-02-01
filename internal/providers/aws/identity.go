package aws

import (
	"crypto/rand"
	"fmt"
)

type AWSIdentity struct {
	AccountID string
	Region    string
	Partition string
}

func NewAWSIdentity(accountID, region string) *AWSIdentity {
	return &AWSIdentity{
		AccountID: accountID,
		Region:    region,
		Partition: "aws",
	}
}

func generateHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return fmt.Sprintf("%x", b)
}

func GenerateVpcID() string          { return "vpc-" + generateHex(9)[:17] }
func GenerateSubnetID() string       { return "subnet-" + generateHex(9)[:17] }
func GenerateSGID() string           { return "sg-" + generateHex(9)[:17] }
func GenerateSGRuleID() string       { return "sgr-" + generateHex(9)[:17] }
func GenerateIGWID() string          { return "igw-" + generateHex(9)[:17] }
func GenerateNATID() string          { return "nat-" + generateHex(9)[:17] }
func GenerateRTBID() string          { return "rtb-" + generateHex(9)[:17] }
func GenerateRTBAssocID() string     { return "rtbassoc-" + generateHex(9)[:17] }
func GenerateEIPAllocID() string     { return "eipalloc-" + generateHex(9)[:17] }
func GenerateENIID() string          { return "eni-" + generateHex(9)[:17] }
func GenerateCIDRAssocID() string    { return "vpc-cidr-assoc-" + generateHex(9)[:17] }
func GenerateDHCPOptionsID() string  { return "dopt-" + generateHex(9)[:17] }
func GenerateACLID() string          { return "acl-" + generateHex(9)[:17] }

// ARN generators
func (id *AWSIdentity) EC2ARN(resourceType, resourceID string) string {
	return fmt.Sprintf("arn:%s:ec2:%s:%s:%s/%s", id.Partition, id.Region, id.AccountID, resourceType, resourceID)
}

func (id *AWSIdentity) ELBv2ARN(resourcePath string) string {
	return fmt.Sprintf("arn:%s:elasticloadbalancing:%s:%s:%s", id.Partition, id.Region, id.AccountID, resourcePath)
}

func (id *AWSIdentity) ECSARN(resourcePath string) string {
	return fmt.Sprintf("arn:%s:ecs:%s:%s:%s", id.Partition, id.Region, id.AccountID, resourcePath)
}

func (id *AWSIdentity) ECRARN(resourcePath string) string {
	return fmt.Sprintf("arn:%s:ecr:%s:%s:%s", id.Partition, id.Region, id.AccountID, resourcePath)
}

func (id *AWSIdentity) IAMARN(resourcePath string) string {
	// IAM ARNs have no region
	return fmt.Sprintf("arn:%s:iam::%s:%s", id.Partition, id.AccountID, resourcePath)
}

func (id *AWSIdentity) S3ARN(bucket string) string {
	return fmt.Sprintf("arn:%s:s3:::%s", id.Partition, bucket)
}

func (id *AWSIdentity) DynamoDBARN(tableName string) string {
	return fmt.Sprintf("arn:%s:dynamodb:%s:%s:table/%s", id.Partition, id.Region, id.AccountID, tableName)
}

func (id *AWSIdentity) LogsARN(logGroupName string) string {
	return fmt.Sprintf("arn:%s:logs:%s:%s:log-group:%s:*", id.Partition, id.Region, id.AccountID, logGroupName)
}

func (id *AWSIdentity) SNSArn(topicName string) string {
	return fmt.Sprintf("arn:%s:sns:%s:%s:%s", id.Partition, id.Region, id.AccountID, topicName)
}

func (id *AWSIdentity) CloudWatchARN(alarmName string) string {
	return fmt.Sprintf("arn:%s:cloudwatch:%s:%s:alarm:%s", id.Partition, id.Region, id.AccountID, alarmName)
}

func (id *AWSIdentity) CodeBuildARN(projectName string) string {
	return fmt.Sprintf("arn:%s:codebuild:%s:%s:project/%s", id.Partition, id.Region, id.AccountID, projectName)
}

func (id *AWSIdentity) CodeDeployARN(resourcePath string) string {
	return fmt.Sprintf("arn:%s:codedeploy:%s:%s:%s", id.Partition, id.Region, id.AccountID, resourcePath)
}

func (id *AWSIdentity) CodePipelineARN(pipelineName string) string {
	return fmt.Sprintf("arn:%s:codepipeline:%s:%s:%s", id.Partition, id.Region, id.AccountID, pipelineName)
}

func (id *AWSIdentity) AutoScalingARN() string {
	return fmt.Sprintf("arn:%s:iam::%s:role/aws-service-role/ecs.application-autoscaling.amazonaws.com/AWSServiceRoleForApplicationAutoScaling_ECSService", id.Partition, id.AccountID)
}
