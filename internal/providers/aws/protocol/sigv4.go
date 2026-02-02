package protocol

import (
	"net/http"
	"strings"
)

type SigV4Info struct {
	Service string
	Region  string
}

func ParseSigV4(r *http.Request) SigV4Info {
	auth := r.Header.Get("Authorization")
	if auth != "" {
		if info, ok := parseSigV4Header(auth); ok {
			return info
		}
	}

	// Fallback: extract service from X-Amz-Target prefix
	target := r.Header.Get("X-Amz-Target")
	if target != "" {
		if service := serviceFromTarget(target); service != "" {
			return SigV4Info{Service: service, Region: "us-east-1"}
		}
	}

	return SigV4Info{}
}

func parseSigV4Header(auth string) (SigV4Info, bool) {
	// Format: AWS4-HMAC-SHA256 Credential=AKID/date/region/service/aws4_request, ...
	if !strings.HasPrefix(auth, "AWS4-HMAC-SHA256") {
		return SigV4Info{}, false
	}

	idx := strings.Index(auth, "Credential=")
	if idx < 0 {
		return SigV4Info{}, false
	}
	credStart := idx + len("Credential=")
	credEnd := strings.Index(auth[credStart:], ",")
	var cred string
	if credEnd < 0 {
		cred = auth[credStart:]
	} else {
		cred = auth[credStart : credStart+credEnd]
	}
	cred = strings.TrimSpace(cred)

	// AKID/date/region/service/aws4_request
	parts := strings.Split(cred, "/")
	if len(parts) < 4 {
		return SigV4Info{}, false
	}

	return SigV4Info{
		Region:  parts[2],
		Service: parts[3],
	}, true
}

// X-Amz-Target prefix to service mapping
var targetPrefixToService = map[string]string{
	"AmazonEC2ContainerServiceV20141113":          "ecs",
	"AmazonEC2ContainerRegistry_V20150921":        "ecr",     // not in original design but common
	"DynamoDB_20120810":                            "dynamodb",
	"Logs_20140328":                                "logs",
	"GraniteServiceVersion20100801":                "monitoring",
	"AmazonSSM":                                    "ssm",
	"AWSApplicationAutoscalingFrontendService":     "application-autoscaling",
	"AnyScaleFrontendService":                      "application-autoscaling",
	"CodeBuild_20161006":                           "codebuild",
	"CodeDeploy_20141006":                          "codedeploy",
	"CodePipeline_20150709":                        "codepipeline",
	"AmazonSNS":                                    "sns",
}

func serviceFromTarget(target string) string {
	parts := strings.SplitN(target, ".", 2)
	if len(parts) < 1 {
		return ""
	}
	prefix := parts[0]
	if svc, ok := targetPrefixToService[prefix]; ok {
		return svc
	}
	return ""
}
