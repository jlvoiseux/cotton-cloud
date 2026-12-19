package aws

import (
	"net/http"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
)

func TestErrorCodesDefaultPerField(t *testing.T) {
	codes := ErrorCodes{NotFound: "NoSuchEntity"}
	nf := toAWSError(&apierr.NotFoundError{Kind: "role", ID: "r"}, codes)
	if nf.Code != "NoSuchEntity" || nf.Status != http.StatusBadRequest {
		t.Errorf("not found: %+v", nf)
	}
	ae := toAWSError(&apierr.AlreadyExistsError{Kind: "role", ID: "r"}, codes)
	if ae.Code != defaultCodes.AlreadyExists {
		t.Errorf("already exists: %+v", ae)
	}
	inv := toAWSError(&apierr.InvalidParameterError{Message: "bad"}, codes)
	if inv.Code != defaultCodes.InvalidParameter {
		t.Errorf("invalid parameter: %+v", inv)
	}
}
