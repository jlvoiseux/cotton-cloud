package protocol

import (
	"net/http"
	"strings"
	"testing"
)

func TestParseSimpleParam(t *testing.T) {
	params := map[string][]string{
		"CidrBlock": {"10.0.0.0/16"},
	}
	result := ParseQueryParams(params)
	if result["CidrBlock"] != "10.0.0.0/16" {
		t.Errorf("CidrBlock = %v, want 10.0.0.0/16", result["CidrBlock"])
	}
}

func TestParseList(t *testing.T) {
	params := map[string][]string{
		"SecurityGroupId.1": {"sg-abc"},
		"SecurityGroupId.2": {"sg-def"},
	}
	result := ParseQueryParams(params)
	list, ok := result["SecurityGroupId"].([]any)
	if !ok {
		t.Fatalf("SecurityGroupId should be []any, got %T", result["SecurityGroupId"])
	}
	if len(list) != 2 {
		t.Fatalf("len = %d, want 2", len(list))
	}
	if list[0] != "sg-abc" || list[1] != "sg-def" {
		t.Errorf("list = %v", list)
	}
}

func TestParseNested(t *testing.T) {
	params := map[string][]string{
		"Filter.1.Name":    {"vpc-id"},
		"Filter.1.Value.1": {"vpc-123"},
	}
	result := ParseQueryParams(params)
	filters, ok := result["Filter"].([]any)
	if !ok {
		t.Fatalf("Filter should be []any, got %T", result["Filter"])
	}
	if len(filters) != 1 {
		t.Fatalf("len = %d, want 1", len(filters))
	}
	f := filters[0].(map[string]any)
	if f["Name"] != "vpc-id" {
		t.Errorf("Name = %v", f["Name"])
	}
	values := f["Value"].([]any)
	if len(values) != 1 || values[0] != "vpc-123" {
		t.Errorf("Value = %v", values)
	}
}

func TestParseDeeplyNested(t *testing.T) {
	params := map[string][]string{
		"TagSpecification.1.ResourceType": {"vpc"},
		"TagSpecification.1.Tag.1.Key":    {"Name"},
		"TagSpecification.1.Tag.1.Value":  {"my-vpc"},
	}
	result := ParseQueryParams(params)
	specs, ok := result["TagSpecification"].([]any)
	if !ok {
		t.Fatalf("TagSpecification should be []any, got %T", result["TagSpecification"])
	}
	spec := specs[0].(map[string]any)
	if spec["ResourceType"] != "vpc" {
		t.Errorf("ResourceType = %v", spec["ResourceType"])
	}
	tags := spec["Tag"].([]any)
	tag := tags[0].(map[string]any)
	if tag["Key"] != "Name" || tag["Value"] != "my-vpc" {
		t.Errorf("tag = %v", tag)
	}
}

func TestParseIpPermissions(t *testing.T) {
	params := map[string][]string{
		"IpPermissions.1.IpProtocol":           {"tcp"},
		"IpPermissions.1.FromPort":             {"80"},
		"IpPermissions.1.ToPort":               {"80"},
		"IpPermissions.1.IpRanges.1.CidrIp":   {"0.0.0.0/0"},
	}
	result := ParseQueryParams(params)
	perms := result["IpPermissions"].([]any)
	perm := perms[0].(map[string]any)
	if perm["IpProtocol"] != "tcp" {
		t.Errorf("IpProtocol = %v", perm["IpProtocol"])
	}
	if perm["FromPort"] != "80" {
		t.Errorf("FromPort = %v", perm["FromPort"])
	}
	ranges := perm["IpRanges"].([]any)
	r := ranges[0].(map[string]any)
	if r["CidrIp"] != "0.0.0.0/0" {
		t.Errorf("CidrIp = %v", r["CidrIp"])
	}
}

func TestDecodeQueryRequest(t *testing.T) {
	body := "Action=CreateVpc&Version=2016-11-15&CidrBlock=10.0.0.0/16"
	req, _ := http.NewRequest("POST", "http://localhost/", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")

	qr, err := DecodeQueryRequest(req)
	if err != nil {
		t.Fatalf("DecodeQueryRequest: %v", err)
	}
	if qr.Action != "CreateVpc" {
		t.Errorf("Action = %q, want CreateVpc", qr.Action)
	}
	if qr.Params["CidrBlock"] != "10.0.0.0/16" {
		t.Errorf("CidrBlock = %v", qr.Params["CidrBlock"])
	}
}

func TestEncodeEC2Response(t *testing.T) {
	type vpcItem struct {
		VpcId string `xml:"vpcId"`
	}
	resp, err := EncodeEC2Response("CreateVpc", "req-123", &vpcItem{VpcId: "vpc-abc"})
	if err != nil {
		t.Fatalf("EncodeEC2Response: %v", err)
	}
	s := string(resp)
	if !strings.Contains(s, "<requestId>req-123</requestId>") {
		t.Error("should contain requestId")
	}
	if !strings.Contains(s, "CreateVpcResponse") {
		t.Error("should contain CreateVpcResponse")
	}
}

func TestEncodeEC2Error(t *testing.T) {
	resp := EncodeEC2Error("InvalidParameterValue", "bad value", "req-123")
	s := string(resp)
	if !strings.Contains(s, "InvalidParameterValue") {
		t.Error("should contain error code")
	}
	if !strings.Contains(s, "req-123") {
		t.Error("should contain request ID")
	}
}

func TestEncodeQueryError(t *testing.T) {
	resp := EncodeQueryError("ValidationError", "bad input", "req-456")
	s := string(resp)
	if !strings.Contains(s, "ValidationError") {
		t.Error("should contain error code")
	}
	if !strings.Contains(s, "<RequestId>req-456</RequestId>") {
		t.Error("should contain request ID")
	}
}
