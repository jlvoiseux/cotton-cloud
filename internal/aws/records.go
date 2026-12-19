package aws

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

// Helpers for the services that keep their resources in the store (RDS,
// ElastiCache).

// Fault is an error with a service's own code.
func Fault(code string, status int, format string, args ...any) error {
	return &Error{Code: code, Message: fmt.Sprintf(format, args...), Status: status}
}

// Invalid is an InvalidParameterValue error.
func Invalid(format string, args ...any) error {
	return Fault("InvalidParameterValue", http.StatusBadRequest, format, args...)
}

// GetOrList returns the object of a kind named id (lowercased, as RDS and
// ElastiCache identifiers are), or every object of the kind when id is "".
func GetOrList(st *store.Store, kind, id string, notFound func(id string) error) ([]*store.Object, error) {
	if id == "" {
		return st.List(kind)
	}
	o, err := st.Get(kind, strings.ToLower(id))
	if err != nil {
		return nil, notFound(id)
	}
	return []*store.Object{o}, nil
}

// DatabaseStatus maps the store phase to an RDS or ElastiCache status;
// failed is the service's name for a failed database.
func DatabaseStatus(o *store.Object, failed string) string {
	switch {
	case o.Deleting:
		return "deleting"
	case o.Phase == store.PhaseStopped:
		// Not "stopped": Tofu's create and modify waiters only accept
		// available, and a stopped environment is Cotton Cloud's notion.
		return "available"
	case o.ObservedGeneration == 0 && o.Phase != store.PhaseActive:
		return "creating"
	case o.Phase == store.PhaseFailed:
		return failed
	case o.Phase != store.PhaseActive || o.ObservedGeneration != o.Generation:
		return "modifying"
	default:
		return "available"
	}
}

// SubnetZone is the availability zone of a subnet, "" if it is gone.
func SubnetZone(st *store.Store, id string) string {
	o, err := st.Get(model.KindSubnet, id)
	if err != nil {
		return ""
	}
	var s model.SubnetSpec
	o.DecodeSpec(&s)
	return s.AvailabilityZone
}

// SubnetGroupVPC checks the subnets of a subnet group exist and share a
// VPC, and returns it with the number of zones they span.
func SubnetGroupVPC(st *store.Store, ids []string) (vpc string, zones int, err error) {
	seen := map[string]bool{}
	for _, id := range ids {
		o, err := st.Get(model.KindSubnet, id)
		if err != nil {
			return "", 0, Fault("InvalidSubnet", http.StatusBadRequest, "The subnet %s does not exist.", id)
		}
		var sub model.SubnetSpec
		o.DecodeSpec(&sub)
		if vpc != "" && sub.VPCID != vpc {
			return "", 0, Fault("InvalidSubnet", http.StatusBadRequest, "Subnets must all be in the same VPC.")
		}
		vpc = sub.VPCID
		seen[sub.AvailabilityZone] = true
	}
	return vpc, len(seen), nil
}
