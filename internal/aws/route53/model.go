package route53

import (
	"sort"
	"strings"

	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Kinds of the Route 53 records. A zone's record sets are its children.
const (
	KindZone      = "route53-hosted-zone"
	KindRecordSet = "route53-record-set"
)

// ZoneSpec is a hosted zone.
type ZoneSpec struct {
	Name            string    `json:"name"` // lower case, with the final dot
	CallerReference string    `json:"callerReference"`
	Comment         string    `json:"comment,omitempty"`
	Private         bool      `json:"private,omitempty"`
	VPCs            []zoneVPC `json:"vpcs,omitempty"`
}

// zoneVPC is a private zone's VPC association.
type zoneVPC struct {
	Region string `xml:"VPCRegion" json:"region"`
	ID     string `xml:"VPCId" json:"id"`
}

// RecordSet is a resource record set as the API spells it.
type RecordSet struct {
	Name            string       `xml:"Name" json:"name"`
	Type            string       `xml:"Type" json:"type"`
	SetIdentifier   string       `xml:"SetIdentifier,omitempty" json:"setIdentifier,omitempty"`
	Weight          *int64       `xml:"Weight,omitempty" json:"weight,omitempty"`
	Region          string       `xml:"Region,omitempty" json:"region,omitempty"`
	Failover        string       `xml:"Failover,omitempty" json:"failover,omitempty"`
	MultiValue      *bool        `xml:"MultiValueAnswer,omitempty" json:"multiValue,omitempty"`
	TTL             *int64       `xml:"TTL,omitempty" json:"ttl,omitempty"`
	ResourceRecords []Value      `xml:"ResourceRecords>ResourceRecord,omitempty" json:"values,omitempty"`
	AliasTarget     *AliasTarget `xml:"AliasTarget,omitempty" json:"alias,omitempty"`
	HealthCheckID   string       `xml:"HealthCheckId,omitempty" json:"healthCheckId,omitempty"`
}

type Value struct {
	Value string `xml:"Value" json:"value"`
}

type AliasTarget struct {
	HostedZoneID         string `xml:"HostedZoneId" json:"hostedZoneId"`
	DNSName              string `xml:"DNSName" json:"dnsName"`
	EvaluateTargetHealth bool   `xml:"EvaluateTargetHealth" json:"evaluateTargetHealth"`
}

// Values returns the record's values.
func (r RecordSet) Values() []string {
	out := make([]string, len(r.ResourceRecords))
	for i, v := range r.ResourceRecords {
		out[i] = v.Value
	}
	return out
}

// fqdn lower-cases a name, decodes Route 53's \052 for "*", and adds the
// final dot.
func fqdn(name string) string {
	name = strings.ToLower(strings.ReplaceAll(name, `\052`, "*"))
	if !strings.HasSuffix(name, ".") {
		name += "."
	}
	return name
}

func recordID(zone, name, typ, setID string) string {
	return zone + "|" + name + "|" + typ + "|" + setID
}

// canonical orders names as Route 53 lists them: by labels from the right.
func canonical(name string) string {
	labels := strings.Split(strings.TrimSuffix(name, "."), ".")
	for i, j := 0, len(labels)-1; i < j; i, j = i+1, j-1 {
		labels[i], labels[j] = labels[j], labels[i]
	}
	return strings.Join(labels, ".")
}

// Records lists a zone's record sets in Route 53's order.
func Records(st *store.Store, zone string) ([]RecordSet, error) {
	objs, err := st.ListChildren(KindRecordSet, zone)
	if err != nil {
		return nil, err
	}
	out := make([]RecordSet, 0, len(objs))
	for _, o := range objs {
		var r RecordSet
		o.DecodeSpec(&r)
		out = append(out, r)
	}
	sort.Slice(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if ca, cb := canonical(a.Name), canonical(b.Name); ca != cb {
			return ca < cb
		}
		if a.Type != b.Type {
			return a.Type < b.Type
		}
		return a.SetIdentifier < b.SetIdentifier
	})
	return out, nil
}

// Zone is a hosted zone with its id.
type Zone struct {
	ID string
	ZoneSpec
}

// Zones lists the hosted zones.
func Zones(st *store.Store) ([]Zone, error) {
	objs, err := st.List(KindZone)
	if err != nil {
		return nil, err
	}
	var out []Zone
	for _, o := range objs {
		if o.Deleting {
			continue
		}
		z := Zone{ID: o.ID}
		o.DecodeSpec(&z.ZoneSpec)
		out = append(out, z)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Name != out[j].Name {
			return canonical(out[i].Name) < canonical(out[j].Name)
		}
		return out[i].ID < out[j].ID
	})
	return out, nil
}
