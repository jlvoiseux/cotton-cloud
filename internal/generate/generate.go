package generate

import "fmt"

func Override(port int) string {
	endpoint := fmt.Sprintf("http://localhost:%d", port)
	return fmt.Sprintf(`provider "aws" {
  region                      = "us-east-1"
  access_key                  = "test"
  secret_key                  = "test"
  skip_credentials_validation = true
  skip_metadata_api_check     = true
  skip_requesting_account_id  = false

  endpoints {
    ec2                    = %q
    ecs                    = %q
    ecr                    = %q
    elbv2                  = %q
    iam                    = %q
    sts                    = %q
    s3                     = %q
    dynamodb               = %q
    cloudwatch             = %q
    cloudwatchlogs         = %q
    sns                    = %q
    codebuild              = %q
    codedeploy             = %q
    codepipeline           = %q
    appautoscaling         = %q
  }

  s3_use_path_style   = true
  s3_force_path_style = true
}
`, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint, endpoint)
}

func TFVars(region string) string {
	return fmt.Sprintf(`aws_profile       = "cotton-cloud"
aws_region        = %q
environment_name  = "cotton"
github_token      = "dummy"
repository_owner  = "cotton-cloud"
repository_name   = "cotton-cloud"
repository_branch = "main"
`, region)
}
