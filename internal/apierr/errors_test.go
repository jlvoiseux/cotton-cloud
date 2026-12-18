package apierr

import (
	"errors"
	"fmt"
	"strings"
	"testing"
)

func TestErrorsMatchThroughWrapping(t *testing.T) {
	errs := []error{
		&NotFoundError{Kind: "vpc", ID: "vpc-1"},
		&AlreadyExistsError{Kind: "vpc", ID: "vpc-1"},
		&DependencyError{Kind: "vpc", ID: "vpc-1", DependentKind: "subnet", DependentID: "subnet-1"},
		&InvalidParameterError{Field: "CidrBlock", Message: "required"},
		&NotImplementedError{Service: "ec2", Operation: "RunInstances"},
	}
	for _, err := range errs {
		wrapped := fmt.Errorf("context: %w", err)
		if !errors.Is(wrapped, err) {
			t.Errorf("errors.Is failed for %T", err)
		}
		if err.Error() == "" {
			t.Errorf("%T has an empty message", err)
		}
	}
}

func TestErrorsAsByType(t *testing.T) {
	var nf *NotFoundError
	if !errors.As(fmt.Errorf("x: %w", &NotFoundError{Kind: "vpc", ID: "vpc-1"}), &nf) || nf.ID != "vpc-1" {
		t.Errorf("errors.As did not recover *NotFoundError")
	}
}

func TestNotImplementedNamesTheOperation(t *testing.T) {
	err := &NotImplementedError{Service: "ec2", Operation: "RunInstances"}
	if !strings.Contains(err.Error(), "ec2:RunInstances") {
		t.Errorf("message %q does not name the operation", err.Error())
	}
}
