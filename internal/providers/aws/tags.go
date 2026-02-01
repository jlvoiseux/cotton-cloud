package aws

import (
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

func ParseEC2Tags(tagList []any) map[string]string {
	return awsutil.ParseEC2Tags(tagList)
}

func FormatEC2Tags(tags map[string]string) []map[string]string {
	return awsutil.FormatEC2Tags(tags)
}

func ParseECSTags(tagList []any) map[string]string {
	return awsutil.ParseECSTags(tagList)
}

func FormatECSTags(tags map[string]string) []map[string]string {
	return awsutil.FormatECSTags(tags)
}

func ParseIAMTags(tagList []any) map[string]string {
	return awsutil.ParseIAMTags(tagList)
}

func FormatIAMTags(tags map[string]string) []map[string]string {
	return awsutil.FormatIAMTags(tags)
}

func ParseTagSpecifications(specs []any) map[string]string {
	return awsutil.ParseTagSpecifications(specs)
}
