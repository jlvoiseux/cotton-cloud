// Package route53 serves Route 53 hosted zones and record sets (REST-XML),
// which the DNS responder in internal/dns answers from.
//
// Changes apply at once: every change is INSYNC. Public and private zones
// are both served to every client (the Mac and every cluster); a private
// zone's VPC associations are records. Routing policies (weights,
// failover, latency) are accepted and recorded; the responder answers with
// every set of a name.
package route53

import (
	"crypto/rand"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

const namespace = "https://route53.amazonaws.com/doc/2013-04-01/"

// NameServers are what every zone's delegation set reports. They are the
// responder's address on the Mac as names only: nothing delegates to them.
var NameServers = []string{"ns-1.cotton.internal", "ns-2.cotton.internal"}

type service struct {
	id aws.Identity
	st *store.Store
}

type apiError struct {
	status        int
	code, message string
}

func (e *apiError) Error() string { return e.code + ": " + e.message }

func errorf(status int, code, format string, args ...any) error {
	return &apiError{status, code, fmt.Sprintf(format, args...)}
}

func New(id aws.Identity, st *store.Store) *aws.RestService {
	s := &service{id: id, st: st}
	mux := http.NewServeMux()
	const v = "/2013-04-01"
	handle := func(pattern string, status int, fn func(r *http.Request) (any, error)) {
		mux.HandleFunc(pattern, func(w http.ResponseWriter, r *http.Request) {
			body, err := fn(r)
			if err != nil {
				writeError(w, err)
				return
			}
			w.Header().Set("Content-Type", "text/xml")
			w.WriteHeader(status)
			w.Write([]byte(xml.Header))
			xml.NewEncoder(w).Encode(body)
		})
	}
	handle("POST "+v+"/hostedzone", http.StatusCreated, s.createHostedZone)
	handle("GET "+v+"/hostedzone", 200, s.listHostedZones)
	handle("GET "+v+"/hostedzonesbyname", 200, s.listHostedZonesByName)
	handle("GET "+v+"/hostedzonecount", 200, s.getHostedZoneCount)
	handle("GET "+v+"/hostedzone/{id}", 200, s.getHostedZone)
	handle("DELETE "+v+"/hostedzone/{id}", 200, s.deleteHostedZone)
	handle("POST "+v+"/hostedzone/{id}", 200, s.updateComment)
	handle("POST "+v+"/hostedzone/{id}/rrset", 200, s.changeRecordSets)
	handle("POST "+v+"/hostedzone/{id}/rrset/", 200, s.changeRecordSets)
	handle("GET "+v+"/hostedzone/{id}/rrset", 200, s.listRecordSets)
	handle("GET "+v+"/hostedzone/{id}/rrset/", 200, s.listRecordSets)
	handle("POST "+v+"/hostedzone/{id}/associatevpc", 200, s.associateVPC)
	handle("POST "+v+"/hostedzone/{id}/disassociatevpc", 200, s.disassociateVPC)
	handle("GET "+v+"/hostedzone/{id}/dnssec", 200, s.getDNSSEC)
	handle("GET "+v+"/change/{id}", 200, s.getChange)
	handle("GET "+v+"/tags/{type}/{id}", 200, s.listTags)
	handle("POST "+v+"/tags/{type}/{id}", 200, s.changeTags)
	handle("POST "+v+"/tags/{type}", 200, s.listTagsForResources)
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) {
		writeError(w, errorf(http.StatusNotImplemented, "NotImplemented", "Cotton Cloud does not implement %s %s", r.Method, r.URL.Path))
	})
	return &aws.RestService{Name: "route53", Handler: mux}
}

func writeError(w http.ResponseWriter, err error) {
	var e *apiError
	if !errors.As(err, &e) {
		e = &apiError{http.StatusInternalServerError, "InternalFailure", err.Error()}
	}
	w.Header().Set("Content-Type", "text/xml")
	w.WriteHeader(e.status)
	fmt.Fprintf(w, `<?xml version="1.0"?>
<ErrorResponse xmlns="%s"><Error><Type>Sender</Type><Code>%s</Code><Message>%s</Message></Error><RequestId>%s</RequestId></ErrorResponse>`,
		namespace, e.code, xmlEscape(e.message), w.Header().Get("x-amzn-RequestId"))
}

func xmlEscape(s string) string {
	var b strings.Builder
	xml.EscapeText(&b, []byte(s))
	return b.String()
}

func readXML(r *http.Request, v any) error {
	b, err := io.ReadAll(io.LimitReader(r.Body, 32<<20))
	if err != nil {
		return err
	}
	if err := xml.Unmarshal(b, v); err != nil {
		return errorf(400, "InvalidInput", "could not parse the request: %v", err)
	}
	return nil
}

// zoneID strips the /hostedzone/ prefix some clients keep.
func zoneID(id string) string {
	id = strings.TrimPrefix(id, "/hostedzone/")
	return strings.TrimPrefix(id, "hostedzone/")
}

func newID(prefix string) string {
	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"
	b := make([]byte, 20)
	rand.Read(b)
	for i := range b {
		b[i] = alphabet[int(b[i])%len(alphabet)]
	}
	return prefix + string(b)
}

// --- shapes ---

type hostedZone struct {
	ID              string `xml:"Id"`
	Name            string `xml:"Name"`
	CallerReference string `xml:"CallerReference"`
	Config          struct {
		Comment     string `xml:"Comment,omitempty"`
		PrivateZone bool   `xml:"PrivateZone"`
	} `xml:"Config"`
	ResourceRecordSetCount int `xml:"ResourceRecordSetCount"`
}

type changeInfo struct {
	ID          string `xml:"Id"`
	Status      string `xml:"Status"`
	SubmittedAt string `xml:"SubmittedAt"`
	Comment     string `xml:"Comment,omitempty"`
}

type delegationSet struct {
	NameServers []string `xml:"NameServers>NameServer"`
}

func insync(comment string) changeInfo {
	return changeInfo{ID: "/change/" + newID("C"), Status: "INSYNC",
		SubmittedAt: time.Now().UTC().Format(time.RFC3339), Comment: comment}
}

func (s *service) zone(id string) (*store.Object, ZoneSpec, error) {
	var spec ZoneSpec
	o, err := s.st.Get(KindZone, zoneID(id))
	if err != nil || o.Deleting {
		return nil, spec, errorf(404, "NoSuchHostedZone", "No hosted zone found with ID: %s", zoneID(id))
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

func (s *service) hostedZone(o *store.Object, spec ZoneSpec) hostedZone {
	z := hostedZone{ID: "/hostedzone/" + o.ID, Name: spec.Name, CallerReference: spec.CallerReference}
	z.Config.Comment = spec.Comment
	z.Config.PrivateZone = spec.Private
	recs, _ := s.st.ListChildren(KindRecordSet, o.ID)
	z.ResourceRecordSetCount = len(recs)
	return z
}

// --- zones ---

type createHostedZoneRequest struct {
	Name             string `xml:"Name"`
	CallerReference  string `xml:"CallerReference"`
	VPC              *VPC   `xml:"VPC"`
	HostedZoneConfig *struct {
		Comment     string `xml:"Comment"`
		PrivateZone bool   `xml:"PrivateZone"`
	} `xml:"HostedZoneConfig"`
	DelegationSetID string `xml:"DelegationSetId"`
}

type createHostedZoneResponse struct {
	XMLName       xml.Name       `xml:"CreateHostedZoneResponse"`
	Xmlns         string         `xml:"xmlns,attr"`
	HostedZone    hostedZone     `xml:"HostedZone"`
	ChangeInfo    changeInfo     `xml:"ChangeInfo"`
	DelegationSet *delegationSet `xml:"DelegationSet,omitempty"`
	VPC           *VPC           `xml:"VPC,omitempty"`
}

func validName(name string) bool {
	if len(name) > 255 || name == "." || name == "" {
		return false
	}
	for _, l := range strings.Split(strings.TrimSuffix(name, "."), ".") {
		if l == "" || len(l) > 63 {
			return false
		}
	}
	return true
}

func (s *service) createHostedZone(r *http.Request) (any, error) {
	var req createHostedZoneRequest
	if err := readXML(r, &req); err != nil {
		return nil, err
	}
	if req.CallerReference == "" {
		return nil, errorf(400, "InvalidInput", "CallerReference is required")
	}
	name := Fqdn(req.Name)
	if !validName(name) {
		return nil, errorf(400, "InvalidDomainName", "%s is not a valid domain name", req.Name)
	}
	zones, err := Zones(s.st)
	if err != nil {
		return nil, err
	}
	for _, z := range zones {
		if z.CallerReference == req.CallerReference {
			return nil, errorf(409, "HostedZoneAlreadyExists", "A hosted zone has already been created with the specified caller reference.")
		}
	}
	spec := ZoneSpec{Name: name, CallerReference: req.CallerReference}
	if c := req.HostedZoneConfig; c != nil {
		spec.Comment = c.Comment
		spec.Private = c.PrivateZone
	}
	if req.VPC != nil {
		spec.Private = true
		spec.VPCs = []VPC{*req.VPC}
	} else if spec.Private {
		return nil, errorf(400, "InvalidInput", "A private hosted zone needs a VPC")
	}
	o, err := s.st.Create(KindZone, newID("Z"), "", spec, nil)
	if err != nil {
		return nil, err
	}
	s.st.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhaseActive})
	// Every zone starts with its SOA and NS records.
	ttl := func(n int64) *int64 { return &n }
	soa := RecordSet{Name: name, Type: "SOA", TTL: ttl(900), ResourceRecords: []Value{{
		NameServers[0] + ". hostmaster.cotton.internal. 1 7200 900 1209600 86400"}}}
	var ns []Value
	for _, n := range NameServers {
		ns = append(ns, Value{n + "."})
	}
	nsSet := RecordSet{Name: name, Type: "NS", TTL: ttl(172800), ResourceRecords: ns}
	for _, rs := range []RecordSet{soa, nsSet} {
		if _, err := s.st.Create(KindRecordSet, recordID(o.ID, rs.Name, rs.Type, ""), o.ID, rs, nil); err != nil {
			return nil, err
		}
	}
	res := &createHostedZoneResponse{Xmlns: namespace, HostedZone: s.hostedZone(o, spec), ChangeInfo: insync("")}
	if spec.Private {
		res.VPC = req.VPC
	} else {
		res.DelegationSet = &delegationSet{NameServers: NameServers}
	}
	return res, nil
}

type getHostedZoneResponse struct {
	XMLName       xml.Name       `xml:"GetHostedZoneResponse"`
	Xmlns         string         `xml:"xmlns,attr"`
	HostedZone    hostedZone     `xml:"HostedZone"`
	DelegationSet *delegationSet `xml:"DelegationSet,omitempty"`
	VPCs          []VPC          `xml:"VPCs>VPC,omitempty"`
}

func (s *service) getHostedZone(r *http.Request) (any, error) {
	o, spec, err := s.zone(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	res := &getHostedZoneResponse{Xmlns: namespace, HostedZone: s.hostedZone(o, spec)}
	if spec.Private {
		res.VPCs = spec.VPCs
	} else {
		res.DelegationSet = &delegationSet{NameServers: NameServers}
	}
	return res, nil
}

type listHostedZonesResponse struct {
	XMLName     xml.Name     `xml:"ListHostedZonesResponse"`
	Xmlns       string       `xml:"xmlns,attr"`
	HostedZones []hostedZone `xml:"HostedZones>HostedZone"`
	Marker      string       `xml:"Marker"`
	IsTruncated bool         `xml:"IsTruncated"`
	NextMarker  string       `xml:"NextMarker,omitempty"`
	MaxItems    string       `xml:"MaxItems"`
}

func maxItems(r *http.Request) int {
	n, err := strconv.Atoi(r.URL.Query().Get("maxitems"))
	if err != nil || n <= 0 || n > 100 {
		return 100
	}
	return n
}

func (s *service) listHostedZones(r *http.Request) (any, error) {
	zones, err := Zones(s.st)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	marker, max := q.Get("marker"), maxItems(r)
	vpc := q.Get("vpcid")
	res := &listHostedZonesResponse{Xmlns: namespace, Marker: marker, MaxItems: strconv.Itoa(max), HostedZones: []hostedZone{}}
	started := marker == ""
	for _, z := range zones {
		if !started {
			started = z.ID == marker
			if !started {
				continue
			}
		}
		if vpc != "" && !slices.ContainsFunc(z.VPCs, func(v VPC) bool { return v.ID == vpc }) {
			continue
		}
		if len(res.HostedZones) == max {
			res.IsTruncated, res.NextMarker = true, z.ID
			break
		}
		o, _ := s.st.Get(KindZone, z.ID)
		res.HostedZones = append(res.HostedZones, s.hostedZone(o, z.ZoneSpec))
	}
	return res, nil
}

type listHostedZonesByNameResponse struct {
	XMLName          xml.Name     `xml:"ListHostedZonesByNameResponse"`
	Xmlns            string       `xml:"xmlns,attr"`
	HostedZones      []hostedZone `xml:"HostedZones>HostedZone"`
	DNSName          string       `xml:"DNSName,omitempty"`
	HostedZoneID     string       `xml:"HostedZoneId,omitempty"`
	IsTruncated      bool         `xml:"IsTruncated"`
	NextDNSName      string       `xml:"NextDNSName,omitempty"`
	NextHostedZoneID string       `xml:"NextHostedZoneId,omitempty"`
	MaxItems         string       `xml:"MaxItems"`
}

func (s *service) listHostedZonesByName(r *http.Request) (any, error) {
	zones, err := Zones(s.st)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	name, id, max := q.Get("dnsname"), zoneID(q.Get("hostedzoneid")), maxItems(r)
	res := &listHostedZonesByNameResponse{Xmlns: namespace, DNSName: name, HostedZoneID: id, MaxItems: strconv.Itoa(max), HostedZones: []hostedZone{}}
	start := ""
	if name != "" {
		start = canonical(Fqdn(name))
	}
	for _, z := range zones {
		c := canonical(z.Name)
		if c < start || (c == start && id != "" && z.ID < id) {
			continue
		}
		if len(res.HostedZones) == max {
			res.IsTruncated, res.NextDNSName, res.NextHostedZoneID = true, z.Name, z.ID
			break
		}
		o, _ := s.st.Get(KindZone, z.ID)
		res.HostedZones = append(res.HostedZones, s.hostedZone(o, z.ZoneSpec))
	}
	return res, nil
}

type getHostedZoneCountResponse struct {
	XMLName xml.Name `xml:"GetHostedZoneCountResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Count   int      `xml:"HostedZoneCount"`
}

func (s *service) getHostedZoneCount(r *http.Request) (any, error) {
	zones, err := Zones(s.st)
	return &getHostedZoneCountResponse{Xmlns: namespace, Count: len(zones)}, err
}

type changeResponse struct {
	XMLName    xml.Name
	Xmlns      string     `xml:"xmlns,attr"`
	ChangeInfo changeInfo `xml:"ChangeInfo"`
}

func changed(name string, info changeInfo) *changeResponse {
	return &changeResponse{XMLName: xml.Name{Local: name}, Xmlns: namespace, ChangeInfo: info}
}

func (s *service) deleteHostedZone(r *http.Request) (any, error) {
	o, spec, err := s.zone(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	recs, err := Records(s.st, o.ID)
	if err != nil {
		return nil, err
	}
	for _, rs := range recs {
		if rs.Name != spec.Name || (rs.Type != "SOA" && rs.Type != "NS") {
			return nil, errorf(400, "HostedZoneNotEmpty", "The specified hosted zone contains non-required resource record sets and so cannot be deleted.")
		}
	}
	for _, rs := range recs {
		s.st.Remove(KindRecordSet, recordID(o.ID, rs.Name, rs.Type, rs.SetIdentifier))
	}
	if err := s.st.Remove(KindZone, o.ID); err != nil {
		return nil, err
	}
	return changed("DeleteHostedZoneResponse", insync("")), nil
}

type updateCommentResponse struct {
	XMLName    xml.Name   `xml:"UpdateHostedZoneCommentResponse"`
	Xmlns      string     `xml:"xmlns,attr"`
	HostedZone hostedZone `xml:"HostedZone"`
}

func (s *service) updateComment(r *http.Request) (any, error) {
	o, spec, err := s.zone(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var req struct {
		Comment string `xml:"Comment"`
	}
	if err := readXML(r, &req); err != nil {
		return nil, err
	}
	spec.Comment = req.Comment
	if err := s.st.UpdateSpec(KindZone, o.ID, spec); err != nil {
		return nil, err
	}
	return &updateCommentResponse{Xmlns: namespace, HostedZone: s.hostedZone(o, spec)}, nil
}

func (s *service) associateVPC(r *http.Request) (any, error) {
	return s.changeVPCs(r, true)
}

func (s *service) disassociateVPC(r *http.Request) (any, error) {
	return s.changeVPCs(r, false)
}

func (s *service) changeVPCs(r *http.Request, add bool) (any, error) {
	o, spec, err := s.zone(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var req struct {
		VPC     VPC    `xml:"VPC"`
		Comment string `xml:"Comment"`
	}
	if err := readXML(r, &req); err != nil {
		return nil, err
	}
	if !spec.Private {
		return nil, errorf(400, "PublicZoneVPCAssociation", "Public hosted zones cannot be associated with a VPC.")
	}
	i := slices.IndexFunc(spec.VPCs, func(v VPC) bool { return v.ID == req.VPC.ID })
	name := "AssociateVPCWithHostedZoneResponse"
	switch {
	case add && i >= 0:
		return nil, errorf(409, "ConflictingDomainExists", "The VPC %s is already associated with the hosted zone.", req.VPC.ID)
	case add:
		spec.VPCs = append(spec.VPCs, req.VPC)
	case i < 0:
		return nil, errorf(404, "VPCAssociationNotFound", "The VPC %s is not associated with the hosted zone.", req.VPC.ID)
	case len(spec.VPCs) == 1:
		return nil, errorf(400, "LastVPCAssociation", "The VPC is the last one associated with the private hosted zone.")
	default:
		spec.VPCs = slices.Delete(spec.VPCs, i, i+1)
		name = "DisassociateVPCFromHostedZoneResponse"
	}
	if err := s.st.UpdateSpec(KindZone, o.ID, spec); err != nil {
		return nil, err
	}
	return changed(name, insync(req.Comment)), nil
}

type getDNSSECResponse struct {
	XMLName xml.Name `xml:"GetDNSSECResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
	Status  struct {
		ServeSignature string `xml:"ServeSignature"`
	} `xml:"Status"`
	KeySigningKeys struct{} `xml:"KeySigningKeys"`
}

func (s *service) getDNSSEC(r *http.Request) (any, error) {
	if _, _, err := s.zone(r.PathValue("id")); err != nil {
		return nil, err
	}
	res := &getDNSSECResponse{Xmlns: namespace}
	res.Status.ServeSignature = "NOT_SIGNING"
	return res, nil
}

func (s *service) getChange(r *http.Request) (any, error) {
	id := strings.TrimPrefix(r.PathValue("id"), "/change/")
	return changed("GetChangeResponse", changeInfo{ID: "/change/" + id, Status: "INSYNC",
		SubmittedAt: time.Now().UTC().Format(time.RFC3339)}), nil
}

// --- record sets ---

type changeBatchRequest struct {
	ChangeBatch struct {
		Comment string `xml:"Comment"`
		Changes []struct {
			Action    string    `xml:"Action"`
			RecordSet RecordSet `xml:"ResourceRecordSet"`
		} `xml:"Changes>Change"`
	} `xml:"ChangeBatch"`
}

var recordTypes = []string{"A", "AAAA", "CAA", "CNAME", "DS", "HTTPS", "MX", "NAPTR", "NS", "PTR", "SOA", "SPF", "SRV", "SSHFP", "SVCB", "TLSA", "TXT"}

func invalidBatch(format string, args ...any) error {
	return errorf(400, "InvalidChangeBatch", format, args...)
}

func (s *service) changeRecordSets(r *http.Request) (any, error) {
	o, spec, err := s.zone(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var req changeBatchRequest
	if err := readXML(r, &req); err != nil {
		return nil, err
	}
	if len(req.ChangeBatch.Changes) == 0 {
		return nil, errorf(400, "InvalidInput", "ChangeBatch has no changes")
	}
	existing, err := Records(s.st, o.ID)
	if err != nil {
		return nil, err
	}
	// Apply to a copy first: a batch is all or nothing.
	sets := map[string]RecordSet{}
	for _, rs := range existing {
		sets[recordID(o.ID, rs.Name, rs.Type, rs.SetIdentifier)] = rs
	}
	before := map[string]bool{}
	for k := range sets {
		before[k] = true
	}
	for _, c := range req.ChangeBatch.Changes {
		rs := c.RecordSet
		rs.Name = Fqdn(rs.Name)
		if rs.Name != spec.Name && !strings.HasSuffix(rs.Name, "."+spec.Name) {
			return nil, invalidBatch("RRSet with DNS name %s is not permitted in zone %s", rs.Name, spec.Name)
		}
		if !slices.Contains(recordTypes, rs.Type) {
			return nil, invalidBatch("Invalid type %q", rs.Type)
		}
		if c.Action != "DELETE" {
			if rs.AliasTarget == nil && (len(rs.ResourceRecords) == 0 || rs.TTL == nil) {
				return nil, invalidBatch("Invalid request: Expected exactly one of [AliasTarget, all of [TTL, and ResourceRecords]], but found none in Change with [Action=%s, Name=%s, Type=%s]", c.Action, rs.Name, rs.Type)
			}
			if rs.AliasTarget != nil && len(rs.ResourceRecords) > 0 {
				return nil, invalidBatch("Alias and resource records are mutually exclusive for %s %s", rs.Name, rs.Type)
			}
			if rs.AliasTarget != nil {
				rs.AliasTarget.DNSName = Fqdn(rs.AliasTarget.DNSName)
				rs.AliasTarget.HostedZoneID = zoneID(rs.AliasTarget.HostedZoneID)
			}
		}
		key := recordID(o.ID, rs.Name, rs.Type, rs.SetIdentifier)
		cur, exists := sets[key]
		switch c.Action {
		case "CREATE":
			if exists {
				return nil, invalidBatch("Tried to create resource record set [name='%s', type='%s'] but it already exists", rs.Name, rs.Type)
			}
			fallthrough
		case "UPSERT":
			if err := checkCNAME(sets, rs); err != nil {
				return nil, err
			}
			sets[key] = rs
		case "DELETE":
			if !exists || !sameValues(cur, rs) {
				return nil, invalidBatch("Tried to delete resource record set [name='%s', type='%s'] but it was not found", rs.Name, rs.Type)
			}
			if rs.Name == spec.Name && (rs.Type == "SOA" || rs.Type == "NS") {
				return nil, invalidBatch("A HostedZone must contain at least one NS record and one SOA record for the zone itself.")
			}
			delete(sets, key)
		default:
			return nil, errorf(400, "InvalidInput", "Invalid action %q", c.Action)
		}
	}
	for k := range before {
		if _, ok := sets[k]; !ok {
			if err := s.st.Remove(KindRecordSet, k); err != nil {
				return nil, err
			}
		}
	}
	for k, rs := range sets {
		if before[k] {
			if err := s.st.UpdateSpec(KindRecordSet, k, rs); err != nil {
				return nil, err
			}
			continue
		}
		if _, err := s.st.Create(KindRecordSet, k, o.ID, rs, nil); err != nil {
			return nil, err
		}
	}
	return changed("ChangeResourceRecordSetsResponse", insync(req.ChangeBatch.Comment)), nil
}

// checkCNAME refuses a CNAME beside other records of its name, and the
// other way round.
func checkCNAME(sets map[string]RecordSet, rs RecordSet) error {
	for _, other := range sets {
		if other.Name != rs.Name || other.Type == rs.Type {
			continue
		}
		if other.Type == "CNAME" || rs.Type == "CNAME" {
			return invalidBatch("RRSet of type CNAME with DNS name %s is not permitted as it conflicts with other records with the same DNS name in zone", rs.Name)
		}
	}
	return nil
}

// sameValues reports whether a DELETE names the set as it is.
func sameValues(cur, del RecordSet) bool {
	if del.AliasTarget != nil {
		return cur.AliasTarget != nil && Fqdn(del.AliasTarget.DNSName) == cur.AliasTarget.DNSName
	}
	if del.TTL != nil && cur.TTL != nil && *del.TTL != *cur.TTL {
		return false
	}
	a, b := cur.Values(), del.Values()
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

type listRecordSetsResponse struct {
	XMLName              xml.Name    `xml:"ListResourceRecordSetsResponse"`
	Xmlns                string      `xml:"xmlns,attr"`
	ResourceRecordSets   []RecordSet `xml:"ResourceRecordSets>ResourceRecordSet"`
	IsTruncated          bool        `xml:"IsTruncated"`
	NextRecordName       string      `xml:"NextRecordName,omitempty"`
	NextRecordType       string      `xml:"NextRecordType,omitempty"`
	NextRecordIdentifier string      `xml:"NextRecordIdentifier,omitempty"`
	MaxItems             string      `xml:"MaxItems"`
}

func (s *service) listRecordSets(r *http.Request) (any, error) {
	o, _, err := s.zone(r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	recs, err := Records(s.st, o.ID)
	if err != nil {
		return nil, err
	}
	q := r.URL.Query()
	max := maxItems(r)
	if q.Get("maxitems") != "" {
		if n, err := strconv.Atoi(q.Get("maxitems")); err == nil && n > 0 && n <= 300 {
			max = n
		}
	} else {
		max = 300
	}
	name, typ, ident := q.Get("name"), q.Get("type"), q.Get("identifier")
	if typ != "" && name == "" {
		return nil, errorf(400, "InvalidInput", "The input is not valid: type is given without name")
	}
	res := &listRecordSetsResponse{Xmlns: namespace, MaxItems: strconv.Itoa(max), ResourceRecordSets: []RecordSet{}}
	start := ""
	if name != "" {
		start = canonical(Fqdn(name))
	}
	for _, rs := range recs {
		c := canonical(rs.Name)
		if c < start {
			continue
		}
		if c == start && typ != "" && (rs.Type < typ || (rs.Type == typ && ident != "" && rs.SetIdentifier < ident)) {
			continue
		}
		if len(res.ResourceRecordSets) == max {
			res.IsTruncated, res.NextRecordName, res.NextRecordType = true, rs.Name, rs.Type
			res.NextRecordIdentifier = rs.SetIdentifier
			break
		}
		out := rs
		out.Name = strings.ReplaceAll(out.Name, "*", `\052`)
		res.ResourceRecordSets = append(res.ResourceRecordSets, out)
	}
	return res, nil
}

// --- tags ---

type tag struct {
	Key   string `xml:"Key"`
	Value string `xml:"Value"`
}

type resourceTagSet struct {
	ResourceType string `xml:"ResourceType"`
	ResourceID   string `xml:"ResourceId"`
	Tags         []tag  `xml:"Tags>Tag"`
}

type listTagsResponse struct {
	XMLName        xml.Name       `xml:"ListTagsForResourceResponse"`
	Xmlns          string         `xml:"xmlns,attr"`
	ResourceTagSet resourceTagSet `xml:"ResourceTagSet"`
}

func (s *service) tagged(typ, id string) (*store.Object, error) {
	if typ != "hostedzone" {
		return nil, errorf(400, "InvalidInput", "Cotton Cloud tags hosted zones only, not %s", typ)
	}
	o, _, err := s.zone(id)
	return o, err
}

func tagSet(typ string, o *store.Object) resourceTagSet {
	set := resourceTagSet{ResourceType: typ, ResourceID: o.ID, Tags: []tag{}}
	keys := make([]string, 0, len(o.Tags))
	for k := range o.Tags {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	for _, k := range keys {
		set.Tags = append(set.Tags, tag{k, o.Tags[k]})
	}
	return set
}

func (s *service) listTags(r *http.Request) (any, error) {
	o, err := s.tagged(r.PathValue("type"), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	return &listTagsResponse{Xmlns: namespace, ResourceTagSet: tagSet(r.PathValue("type"), o)}, nil
}

type changeTagsResponse struct {
	XMLName xml.Name `xml:"ChangeTagsForResourceResponse"`
	Xmlns   string   `xml:"xmlns,attr"`
}

func (s *service) changeTags(r *http.Request) (any, error) {
	o, err := s.tagged(r.PathValue("type"), r.PathValue("id"))
	if err != nil {
		return nil, err
	}
	var req struct {
		Add    []tag    `xml:"AddTags>Tag"`
		Remove []string `xml:"RemoveTagKeys>Key"`
	}
	if err := readXML(r, &req); err != nil {
		return nil, err
	}
	tags := o.Tags
	if tags == nil {
		tags = map[string]string{}
	}
	for _, t := range req.Add {
		tags[t.Key] = t.Value
	}
	for _, k := range req.Remove {
		delete(tags, k)
	}
	if err := s.st.SetTags(o.Kind, o.ID, tags); err != nil {
		return nil, err
	}
	return &changeTagsResponse{Xmlns: namespace}, nil
}

type listTagsForResourcesResponse struct {
	XMLName xml.Name         `xml:"ListTagsForResourcesResponse"`
	Xmlns   string           `xml:"xmlns,attr"`
	Sets    []resourceTagSet `xml:"ResourceTagSets>ResourceTagSet"`
}

func (s *service) listTagsForResources(r *http.Request) (any, error) {
	var req struct {
		IDs []string `xml:"ResourceIds>ResourceId"`
	}
	if err := readXML(r, &req); err != nil {
		return nil, err
	}
	res := &listTagsForResourcesResponse{Xmlns: namespace}
	for _, id := range req.IDs {
		o, err := s.tagged(r.PathValue("type"), id)
		if err != nil {
			return nil, err
		}
		res.Sets = append(res.Sets, tagSet(r.PathValue("type"), o))
	}
	return res, nil
}
