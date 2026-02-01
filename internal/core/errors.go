package core

import "fmt"

type NotFoundError struct {
	URN string
}

func (e *NotFoundError) Error() string {
	return fmt.Sprintf("resource not found: %s", e.URN)
}

type AlreadyExistsError struct {
	URN string
}

func (e *AlreadyExistsError) Error() string {
	return fmt.Sprintf("resource already exists: %s", e.URN)
}

type RefNotFoundError struct {
	URN       string
	Field     string
	TargetURN string
}

func (e *RefNotFoundError) Error() string {
	return fmt.Sprintf("resource %s field %s references non-existent resource %s", e.URN, e.Field, e.TargetURN)
}

type DependencyError struct {
	URN          string
	DependentURN string
}

func (e *DependencyError) Error() string {
	return fmt.Sprintf("cannot delete %s: referenced by %s", e.URN, e.DependentURN)
}

type InvalidParameterError struct {
	Field   string
	Message string
}

func (e *InvalidParameterError) Error() string {
	return fmt.Sprintf("invalid parameter %s: %s", e.Field, e.Message)
}
