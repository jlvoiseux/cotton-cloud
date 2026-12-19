package aws

import (
	"errors"
	"net/http"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
)

// Error is an AWS API error as the client sees it. Services return one when
// they need a precise code (InvalidVpcID.NotFound, NoSuchEntity, ...).
type Error struct {
	Code    string
	Message string
	Status  int
}

func (e *Error) Error() string { return e.Code + ": " + e.Message }

// NotImplementedCode is deliberately not a code the AWS provider tolerates
// (it ignores some "NotImplemented" and "UnsupportedOperation" errors on
// reads). An unsupported operation must fail the apply, not pass silently.
const NotImplementedCode = "CottonCloudNotImplemented"

func NotImplemented(service, operation string) *Error {
	return &Error{
		Code:    NotImplementedCode,
		Message: (&apierr.NotImplementedError{Service: service, Operation: operation}).Error(),
		Status:  http.StatusNotImplemented,
	}
}

// ErrorCodes holds a service's codes for the shared apierr errors.
type ErrorCodes struct {
	NotFound         string
	NotFoundStatus   int
	AlreadyExists    string
	InvalidParameter string
}

var defaultCodes = ErrorCodes{
	NotFound:         "ResourceNotFoundException",
	NotFoundStatus:   http.StatusBadRequest,
	AlreadyExists:    "ResourceAlreadyExistsException",
	InvalidParameter: "InvalidParameterValue",
}

// withDefaults fills the fields a service left empty.
func (c ErrorCodes) withDefaults() ErrorCodes {
	if c.NotFound == "" {
		c.NotFound = defaultCodes.NotFound
	}
	if c.NotFoundStatus == 0 {
		c.NotFoundStatus = defaultCodes.NotFoundStatus
	}
	if c.AlreadyExists == "" {
		c.AlreadyExists = defaultCodes.AlreadyExists
	}
	if c.InvalidParameter == "" {
		c.InvalidParameter = defaultCodes.InvalidParameter
	}
	return c
}

// toAWSError maps any error a service returns to the error the client sees.
func toAWSError(err error, codes ErrorCodes) *Error {
	codes = codes.withDefaults()
	var (
		awsErr  *Error
		nf      *apierr.NotFoundError
		ae      *apierr.AlreadyExistsError
		inv     *apierr.InvalidParameterError
		notImpl *apierr.NotImplementedError
	)
	switch {
	case errors.As(err, &awsErr):
		return awsErr
	case errors.As(err, &notImpl):
		return NotImplemented(notImpl.Service, notImpl.Operation)
	case errors.As(err, &nf):
		return &Error{Code: codes.NotFound, Message: err.Error(), Status: codes.NotFoundStatus}
	case errors.As(err, &ae):
		return &Error{Code: codes.AlreadyExists, Message: err.Error(), Status: http.StatusConflict}
	case errors.As(err, &inv):
		return &Error{Code: codes.InvalidParameter, Message: err.Error(), Status: http.StatusBadRequest}
	default:
		return &Error{Code: "InternalFailure", Message: err.Error(), Status: http.StatusInternalServerError}
	}
}
