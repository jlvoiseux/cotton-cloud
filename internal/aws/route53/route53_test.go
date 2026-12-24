package route53_test

import (
	"context"
	"errors"
	"fmt"
	"net/http/httptest"
	"strings"
	"testing"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkr53 "github.com/aws/aws-sdk-go-v2/service/route53"
	"github.com/aws/aws-sdk-go-v2/service/route53/types"
	"github.com/aws/smithy-go"

	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/aws/route53"
	"github.com/jlvoiseux/cotton-cloud/internal/awstest"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func setup(t *testing.T) (*sdkr53.Client, *store.Store) {
	st, _ := store.Open(":memory:")
	t.Cleanup(func() { st.Close() })
	f := aws.NewFacade()
	f.AddRest(route53.New(aws.Identity{AccountID: "123456789012", Region: "us-east-1", Partition: "aws"}, st))
	srv := httptest.NewServer(f)
	t.Cleanup(srv.Close)
	return sdkr53.NewFromConfig(awstest.Config(t, srv)), st
}

func code(err error) string {
	var ae smithy.APIError
	if errors.As(err, &ae) {
		return ae.ErrorCode()
	}
	return ""
}

func change(action types.ChangeAction, name string, typ types.RRType, values ...string) types.Change {
	rs := &types.ResourceRecordSet{Name: sdkaws.String(name), Type: typ, TTL: sdkaws.Int64(60)}
	for _, v := range values {
		rs.ResourceRecords = append(rs.ResourceRecords, types.ResourceRecord{Value: sdkaws.String(v)})
	}
	return types.Change{Action: action, ResourceRecordSet: rs}
}

func TestZonesAndRecords(t *testing.T) {
	c, st := setup(t)
	ctx := context.Background()
	out, err := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("CottonCloud.Internal"), CallerReference: sdkaws.String("r1"),
		HostedZoneConfig: &types.HostedZoneConfig{Comment: sdkaws.String("tools")}})
	if err != nil {
		t.Fatal(err)
	}
	id := *out.HostedZone.Id
	if *out.HostedZone.Name != "cottoncloud.internal." || len(out.DelegationSet.NameServers) != 2 || out.ChangeInfo.Status != types.ChangeStatusInsync {
		t.Errorf("created %+v %+v", out.HostedZone, out.DelegationSet)
	}
	if _, err := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("x.internal"), CallerReference: sdkaws.String("r1")}); code(err) != "HostedZoneAlreadyExists" {
		t.Errorf("same caller reference: %v", err)
	}
	priv, err := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("dev.internal"), CallerReference: sdkaws.String("r2"),
		VPC: &types.VPC{VPCId: sdkaws.String("vpc-1"), VPCRegion: types.VPCRegionUsEast1}})
	if err != nil {
		t.Fatal(err)
	}
	if !priv.HostedZone.Config.PrivateZone {
		t.Error("zone with a VPC is not private")
	}
	g, err := c.GetHostedZone(ctx, &sdkr53.GetHostedZoneInput{Id: priv.HostedZone.Id})
	if err != nil || len(g.VPCs) != 1 || *g.VPCs[0].VPCId != "vpc-1" {
		t.Errorf("get private: %+v %v", g, err)
	}
	byVPC, _ := c.ListHostedZones(ctx, &sdkr53.ListHostedZonesInput{})
	if len(byVPC.HostedZones) != 2 {
		t.Errorf("list = %d zones", len(byVPC.HostedZones))
	}
	byName, err := c.ListHostedZonesByName(ctx, &sdkr53.ListHostedZonesByNameInput{DNSName: sdkaws.String("dev.internal")})
	if err != nil || *byName.HostedZones[0].Name != "dev.internal." {
		t.Errorf("by name: %+v %v", byName, err)
	}

	ch, err := c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: &id, ChangeBatch: &types.ChangeBatch{
		Changes: []types.Change{
			change(types.ChangeActionCreate, "horde.cottoncloud.internal", types.RRTypeA, "10.20.0.5"),
			change(types.ChangeActionCreate, "*.games.cottoncloud.internal", types.RRTypeCname, "horde.cottoncloud.internal"),
			change(types.ChangeActionUpsert, "cottoncloud.internal", types.RRTypeTxt, `"hello"`),
		}}})
	if err != nil {
		t.Fatal(err)
	}
	if gc, err := c.GetChange(ctx, &sdkr53.GetChangeInput{Id: ch.ChangeInfo.Id}); err != nil || gc.ChangeInfo.Status != types.ChangeStatusInsync {
		t.Errorf("get change: %v", err)
	}
	// A CNAME beside an A record, and an existing CREATE, fail the batch.
	_, err = c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: &id, ChangeBatch: &types.ChangeBatch{
		Changes: []types.Change{
			change(types.ChangeActionCreate, "new.cottoncloud.internal", types.RRTypeA, "10.0.0.1"),
			change(types.ChangeActionCreate, "horde.cottoncloud.internal", types.RRTypeCname, "x"),
		}}})
	if code(err) != "InvalidChangeBatch" {
		t.Errorf("CNAME conflict: %v", err)
	}
	_, err = c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: &id, ChangeBatch: &types.ChangeBatch{
		Changes: []types.Change{change(types.ChangeActionCreate, "other.example.com", types.RRTypeA, "10.0.0.1")}}})
	if code(err) != "InvalidChangeBatch" {
		t.Errorf("name outside the zone: %v", err)
	}
	list, err := c.ListResourceRecordSets(ctx, &sdkr53.ListResourceRecordSetsInput{HostedZoneId: &id})
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, rs := range list.ResourceRecordSets {
		names = append(names, *rs.Name+" "+string(rs.Type))
	}
	want := []string{"cottoncloud.internal. NS", "cottoncloud.internal. SOA", "cottoncloud.internal. TXT", `\052.games.cottoncloud.internal. CNAME`, "horde.cottoncloud.internal. A"}
	if len(names) != len(want) {
		t.Fatalf("records = %q", names)
	}
	for i := range want {
		if names[i] != want[i] {
			t.Errorf("records = %q, want %q", names, want)
			break
		}
	}
	// Paging from a name and type, one at a time.
	page, err := c.ListResourceRecordSets(ctx, &sdkr53.ListResourceRecordSetsInput{HostedZoneId: &id,
		StartRecordName: sdkaws.String("cottoncloud.internal"), StartRecordType: types.RRTypeSoa, MaxItems: sdkaws.Int32(1)})
	if err != nil || len(page.ResourceRecordSets) != 1 || page.ResourceRecordSets[0].Type != types.RRTypeSoa || !page.IsTruncated || page.NextRecordType != types.RRTypeTxt {
		t.Errorf("page: %+v %v", page, err)
	}

	if _, err := c.DeleteHostedZone(ctx, &sdkr53.DeleteHostedZoneInput{Id: &id}); code(err) != "HostedZoneNotEmpty" {
		t.Errorf("delete non-empty zone: %v", err)
	}
	if _, err := c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: &id, ChangeBatch: &types.ChangeBatch{
		Changes: []types.Change{change(types.ChangeActionDelete, "horde.cottoncloud.internal", types.RRTypeA, "10.20.0.6")}}}); code(err) != "InvalidChangeBatch" {
		t.Errorf("delete with other values: %v", err)
	}
	if _, err := c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: &id, ChangeBatch: &types.ChangeBatch{
		Changes: []types.Change{
			change(types.ChangeActionDelete, "horde.cottoncloud.internal", types.RRTypeA, "10.20.0.5"),
			change(types.ChangeActionDelete, `\052.games.cottoncloud.internal`, types.RRTypeCname, "horde.cottoncloud.internal"),
			change(types.ChangeActionDelete, "cottoncloud.internal", types.RRTypeTxt, `"hello"`),
		}}}); err != nil {
		t.Fatal(err)
	}

	if _, err := c.ChangeTagsForResource(ctx, &sdkr53.ChangeTagsForResourceInput{ResourceType: types.TagResourceTypeHostedzone,
		ResourceId: &id, AddTags: []types.Tag{{Key: sdkaws.String("env"), Value: sdkaws.String("tools")}}}); err != nil {
		t.Fatal(err)
	}
	tags, err := c.ListTagsForResource(ctx, &sdkr53.ListTagsForResourceInput{ResourceType: types.TagResourceTypeHostedzone, ResourceId: &id})
	if err != nil || len(tags.ResourceTagSet.Tags) != 1 {
		t.Errorf("tags: %+v %v", tags, err)
	}
	if _, err := c.DeleteHostedZone(ctx, &sdkr53.DeleteHostedZoneInput{Id: &id}); err != nil {
		t.Fatal(err)
	}
	if left, _ := st.List(route53.KindRecordSet); len(left) != 2 {
		t.Errorf("%d record sets left, want the private zone's 2", len(left))
	}
	if _, err := c.GetHostedZone(ctx, &sdkr53.GetHostedZoneInput{Id: &id}); code(err) != "NoSuchHostedZone" {
		t.Errorf("get deleted: %v", err)
	}
}

func TestAliasRecord(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	z, _ := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("cottoncloud.internal"), CallerReference: sdkaws.String("r")})
	_, err := c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: z.HostedZone.Id, ChangeBatch: &types.ChangeBatch{
		Changes: []types.Change{
			change(types.ChangeActionCreate, "lb.cottoncloud.internal", types.RRTypeA, "10.0.0.9"),
			{Action: types.ChangeActionCreate, ResourceRecordSet: &types.ResourceRecordSet{Name: sdkaws.String("www.cottoncloud.internal"), Type: types.RRTypeA,
				AliasTarget: &types.AliasTarget{HostedZoneId: z.HostedZone.Id, DNSName: sdkaws.String("lb.cottoncloud.internal"), EvaluateTargetHealth: false}}},
		}}})
	if err != nil {
		t.Fatal(err)
	}
	out, _ := c.ListResourceRecordSets(ctx, &sdkr53.ListResourceRecordSetsInput{HostedZoneId: z.HostedZone.Id,
		StartRecordName: sdkaws.String("www.cottoncloud.internal"), StartRecordType: types.RRTypeA, MaxItems: sdkaws.Int32(1)})
	if rs := out.ResourceRecordSets[0]; rs.AliasTarget == nil || *rs.AliasTarget.DNSName != "lb.cottoncloud.internal." || rs.TTL != nil {
		t.Errorf("alias = %+v", rs)
	}
}

// Zone names are plain DNS names: they end up in files written as root.
func TestNames(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	for i, name := range []string{"bad name.internal", "a;rm -rf.internal", "x/../y.internal", "*.cottoncloud.internal", "under_score.internal", "a..b"} {
		_, err := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String(name), CallerReference: sdkaws.String(fmt.Sprint(i))})
		if code(err) != "InvalidDomainName" {
			t.Errorf("zone %q: %v", name, err)
		}
	}
	z, err := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("Cos-1.Internal."), CallerReference: sdkaws.String("ok")})
	if err != nil {
		t.Fatal(err)
	}
	for name, ok := range map[string]bool{"*.a.cos-1.internal": true, "_sip._tcp.cos-1.internal": true, "a b.cos-1.internal": false, "a.*.cos-1.internal": false} {
		_, err := c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: z.HostedZone.Id, ChangeBatch: &types.ChangeBatch{
			Changes: []types.Change{change(types.ChangeActionCreate, name, types.RRTypeTxt, `"x"`)}}})
		if (err == nil) != ok {
			t.Errorf("record %q: %v", name, err)
		}
	}
}

// A batch writes only the sets it changes.
func TestBatchWritesChangesOnly(t *testing.T) {
	c, st := setup(t)
	ctx := context.Background()
	z, _ := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("cottoncloud.internal"), CallerReference: sdkaws.String("r")})
	batch := func(ch types.Change) {
		t.Helper()
		if _, err := c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: z.HostedZone.Id,
			ChangeBatch: &types.ChangeBatch{Changes: []types.Change{ch}}}); err != nil {
			t.Fatal(err)
		}
	}
	batch(change(types.ChangeActionCreate, "a.cottoncloud.internal", types.RRTypeA, "10.0.0.1"))
	id := zoneIDOf(z) + "|a.cottoncloud.internal.|A|"
	before, _ := st.Get(route53.KindRecordSet, id)
	batch(change(types.ChangeActionUpsert, "b.cottoncloud.internal", types.RRTypeA, "10.0.0.2"))
	after, _ := st.Get(route53.KindRecordSet, id)
	if before == nil || after == nil || after.Generation != before.Generation {
		t.Errorf("untouched set rewritten: %+v -> %+v", before, after)
	}
}

func zoneIDOf(z *sdkr53.CreateHostedZoneOutput) string {
	return strings.TrimPrefix(*z.HostedZone.Id, "/hostedzone/")
}

func TestRefusedInput(t *testing.T) {
	c, _ := setup(t)
	ctx := context.Background()
	if _, err := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("a.internal"), CallerReference: sdkaws.String("a"),
		DelegationSetId: sdkaws.String("N1")}); code(err) != aws.NotImplementedCode {
		t.Errorf("delegation set: %v", err)
	}
	zone, err := c.CreateHostedZone(ctx, &sdkr53.CreateHostedZoneInput{Name: sdkaws.String("b.internal"), CallerReference: sdkaws.String("b")})
	if err != nil {
		t.Fatal(err)
	}
	for _, rec := range []struct {
		typ   types.RRType
		value string
		ok    bool
	}{{types.RRTypeA, "10.0.0.1", true}, {types.RRTypeAaaa, "fd00::1", true},
		{types.RRTypeA, "lb.internal", false}, {types.RRTypeA, "fd00::1", false}, {types.RRTypeAaaa, "10.0.0.1", false}} {
		_, err := c.ChangeResourceRecordSets(ctx, &sdkr53.ChangeResourceRecordSetsInput{HostedZoneId: zone.HostedZone.Id,
			ChangeBatch: &types.ChangeBatch{Changes: []types.Change{change(types.ChangeActionUpsert, "x.b.internal", rec.typ, rec.value)}}})
		if rec.ok != (err == nil) || !rec.ok && code(err) != "InvalidChangeBatch" {
			t.Errorf("%s %s: %v", rec.typ, rec.value, err)
		}
	}
}
