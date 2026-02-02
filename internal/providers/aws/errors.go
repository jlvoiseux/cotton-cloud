package aws

import (
	"errors"
	"net/http"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

type AWSError struct {
	Code       string
	Message    string
	StatusCode int
}

func MapCoreError(err error, service string) *AWSError {
	var notFound *core.NotFoundError
	var alreadyExists *core.AlreadyExistsError
	var refNotFound *core.RefNotFoundError
	var dependency *core.DependencyError
	var invalidParam *core.InvalidParameterError

	switch {
	case errors.As(err, &notFound):
		return mapNotFoundError(service, notFound.URN)
	case errors.As(err, &alreadyExists):
		return mapAlreadyExistsError(service, alreadyExists.URN)
	case errors.As(err, &refNotFound):
		return &AWSError{
			Code:       serviceErrorCode(service, "InvalidParameterValue"),
			Message:    err.Error(),
			StatusCode: http.StatusBadRequest,
		}
	case errors.As(err, &dependency):
		return mapDependencyError(service, err)
	case errors.As(err, &invalidParam):
		return &AWSError{
			Code:       serviceErrorCode(service, "InvalidParameterValue"),
			Message:    err.Error(),
			StatusCode: http.StatusBadRequest,
		}
	default:
		return &AWSError{
			Code:       "InternalError",
			Message:    err.Error(),
			StatusCode: http.StatusInternalServerError,
		}
	}
}

func mapNotFoundError(service, urn string) *AWSError {
	switch service {
	case "ec2":
		return &AWSError{Code: "InvalidParameterValue", Message: "resource not found: " + urn, StatusCode: 400}
	case "ecs":
		return &AWSError{Code: "ClusterNotFoundException", Message: "resource not found: " + urn, StatusCode: 400}
	case "iam":
		return &AWSError{Code: "NoSuchEntity", Message: "resource not found: " + urn, StatusCode: 404}
	case "elasticloadbalancing":
		return &AWSError{Code: "LoadBalancerNotFound", Message: "resource not found: " + urn, StatusCode: 400}
	case "s3":
		return &AWSError{Code: "NoSuchBucket", Message: "resource not found: " + urn, StatusCode: 404}
	case "dynamodb":
		return &AWSError{Code: "ResourceNotFoundException", Message: "resource not found: " + urn, StatusCode: 400}
	case "logs":
		return &AWSError{Code: "ResourceNotFoundException", Message: "resource not found: " + urn, StatusCode: 400}
	case "monitoring":
		return &AWSError{Code: "ResourceNotFound", Message: "resource not found: " + urn, StatusCode: 404}
	case "sns":
		return &AWSError{Code: "NotFound", Message: "resource not found: " + urn, StatusCode: 404}
	case "ecr":
		return &AWSError{Code: "RepositoryNotFoundException", Message: "resource not found: " + urn, StatusCode: 400}
	default:
		return &AWSError{Code: "ResourceNotFoundException", Message: "resource not found: " + urn, StatusCode: 404}
	}
}

func mapAlreadyExistsError(service, urn string) *AWSError {
	switch service {
	case "ec2":
		return &AWSError{Code: "InvalidVpc.Conflict", Message: "resource already exists: " + urn, StatusCode: 400}
	case "ecs":
		return &AWSError{Code: "ClusterAlreadyExistsException", Message: "already exists: " + urn, StatusCode: 400}
	case "iam":
		return &AWSError{Code: "EntityAlreadyExists", Message: "already exists: " + urn, StatusCode: 409}
	case "s3":
		return &AWSError{Code: "BucketAlreadyExists", Message: "already exists: " + urn, StatusCode: 409}
	default:
		return &AWSError{Code: "ResourceAlreadyExistsException", Message: "already exists: " + urn, StatusCode: 409}
	}
}

func mapDependencyError(service string, err error) *AWSError {
	switch service {
	case "ec2":
		return &AWSError{Code: "DependencyViolation", Message: err.Error(), StatusCode: 400}
	default:
		return &AWSError{Code: "ResourceInUseException", Message: err.Error(), StatusCode: 400}
	}
}

func serviceErrorCode(service, defaultCode string) string {
	switch service {
	case "ec2":
		return "InvalidParameterValue"
	case "iam":
		return "ValidationError"
	default:
		return defaultCode
	}
}
