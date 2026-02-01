package core

import (
	"errors"
	"testing"
)

func TestNotFoundError(t *testing.T) {
	err := &NotFoundError{URN: "urn:cotton:network/net-abc123"}
	if err.Error() == "" {
		t.Fatal("Error() should return non-empty string")
	}

	var target *NotFoundError
	if !errors.As(err, &target) {
		t.Fatal("errors.As should match *NotFoundError")
	}
	if target.URN != "urn:cotton:network/net-abc123" {
		t.Errorf("URN = %q, want %q", target.URN, "urn:cotton:network/net-abc123")
	}
}

func TestAlreadyExistsError(t *testing.T) {
	err := &AlreadyExistsError{URN: "urn:cotton:network/net-abc123"}
	if err.Error() == "" {
		t.Fatal("Error() should return non-empty string")
	}

	var target *AlreadyExistsError
	if !errors.As(err, &target) {
		t.Fatal("errors.As should match *AlreadyExistsError")
	}
}

func TestRefNotFoundError(t *testing.T) {
	err := &RefNotFoundError{
		URN:       "urn:cotton:subnet/subnet-abc",
		Field:     "Spec.NetworkRef",
		TargetURN: "urn:cotton:network/net-missing",
	}
	if err.Error() == "" {
		t.Fatal("Error() should return non-empty string")
	}

	var target *RefNotFoundError
	if !errors.As(err, &target) {
		t.Fatal("errors.As should match *RefNotFoundError")
	}
	if target.Field != "Spec.NetworkRef" {
		t.Errorf("Field = %q, want %q", target.Field, "Spec.NetworkRef")
	}
}

func TestDependencyError(t *testing.T) {
	err := &DependencyError{
		URN:          "urn:cotton:network/net-abc",
		DependentURN: "urn:cotton:subnet/subnet-def",
	}
	if err.Error() == "" {
		t.Fatal("Error() should return non-empty string")
	}

	var target *DependencyError
	if !errors.As(err, &target) {
		t.Fatal("errors.As should match *DependencyError")
	}
}

func TestInvalidParameterError(t *testing.T) {
	err := &InvalidParameterError{
		Field:   "CIDRBlock",
		Message: "invalid CIDR notation",
	}
	if err.Error() == "" {
		t.Fatal("Error() should return non-empty string")
	}

	var target *InvalidParameterError
	if !errors.As(err, &target) {
		t.Fatal("errors.As should match *InvalidParameterError")
	}
	if target.Field != "CIDRBlock" {
		t.Errorf("Field = %q, want %q", target.Field, "CIDRBlock")
	}
}

func TestErrorsImplementErrorInterface(t *testing.T) {
	errs := []error{
		&NotFoundError{URN: "urn:cotton:x/y"},
		&AlreadyExistsError{URN: "urn:cotton:x/y"},
		&RefNotFoundError{URN: "a", Field: "b", TargetURN: "c"},
		&DependencyError{URN: "a", DependentURN: "b"},
		&InvalidParameterError{Field: "f", Message: "m"},
	}
	for _, err := range errs {
		if err.Error() == "" {
			t.Errorf("%T.Error() returned empty string", err)
		}
	}
}

func TestErrorsIs(t *testing.T) {
	original := &NotFoundError{URN: "urn:cotton:network/net-abc"}
	var wrapped error = original

	var target *NotFoundError
	if !errors.As(wrapped, &target) {
		t.Fatal("errors.As should work on wrapped error")
	}

	wrappedAgain := errors.Join(wrapped, &AlreadyExistsError{URN: "other"})
	if !errors.As(wrappedAgain, &target) {
		t.Fatal("errors.As should work through errors.Join")
	}
}
