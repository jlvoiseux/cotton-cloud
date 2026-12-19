// Package apierr defines the errors shared by the store, the reconcilers and
// the AWS facade. The facade maps each of them to the matching AWS error code
// for the service that was called.
package apierr

import "fmt"

// NotFoundError reports that an object of the given kind does not exist.
type NotFoundError struct {
	Kind string
	ID   string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("%s %q not found", e.Kind, e.ID)
}

// AlreadyExistsError reports a create for an object that already exists.
type AlreadyExistsError struct {
	Kind string
	ID   string
}

func (e *AlreadyExistsError) Error() string {
	return fmt.Sprintf("%s %q already exists", e.Kind, e.ID)
}

// InvalidParameterError reports a request parameter that is missing or wrong.
type InvalidParameterError struct {
	Field   string
	Message string
}

func (e *InvalidParameterError) Error() string {
	return fmt.Sprintf("invalid parameter %s: %s", e.Field, e.Message)
}

// NotImplementedError reports an operation that Cotton Cloud does not
// support. Nothing may succeed silently: every unsupported operation ends up
// here, naming the service and the operation.
type NotImplementedError struct {
	Service   string
	Operation string
}

func (e *NotImplementedError) Error() string {
	return fmt.Sprintf("cotton cloud does not implement %s:%s", e.Service, e.Operation)
}
