package aws

import (
	"net/url"
	"testing"

	"github.com/jlvoiseux/cotton_cloud/internal/aws/protocol"
)

func parse(t *testing.T, query string) Params {
	t.Helper()
	v, err := url.ParseQuery(query)
	if err != nil {
		t.Fatal(err)
	}
	return Params(protocol.ParseQueryParams(v))
}

func TestListSpellings(t *testing.T) {
	ec2 := parse(t, "SubnetId.1=subnet-a&SubnetId.2=subnet-b")
	if got := ec2.Strings("SubnetId"); len(got) != 2 || got[1] != "subnet-b" {
		t.Errorf("EC2 list = %v", got)
	}
	member := parse(t, "SubnetIds.member.1=subnet-a&SubnetIds.member.2=subnet-b")
	if got := member.Strings("SubnetIds"); len(got) != 2 || got[0] != "subnet-a" {
		t.Errorf("member list = %v", got)
	}
}

func TestTagSpellings(t *testing.T) {
	ec2 := parse(t, "TagSpecification.1.ResourceType=vpc&TagSpecification.1.Tag.1.Key=Name&TagSpecification.1.Tag.1.Value=dev")
	if got := ec2.EC2TagSpecifications("vpc"); got["Name"] != "dev" {
		t.Errorf("EC2 tags = %v", got)
	}
	if got := ec2.EC2TagSpecifications("subnet"); len(got) != 0 {
		t.Errorf("tags for another resource type = %v", got)
	}
	query := parse(t, "Tags.member.1.Key=env&Tags.member.1.Value=prod")
	if got := query.Tags("Tags"); got["env"] != "prod" {
		t.Errorf("query tags = %v", got)
	}
	jsonList := Params{"tags": []any{map[string]any{"Key": "env", "Value": "prod"}}}
	if got := jsonList.Tags("tags"); got["env"] != "prod" {
		t.Errorf("JSON list tags = %v", got)
	}
	jsonMap := Params{"tags": map[string]any{"env": "prod"}}
	if got := jsonMap.Tags("tags"); got["env"] != "prod" {
		t.Errorf("JSON map tags = %v", got)
	}
}

func TestScalars(t *testing.T) {
	p := Params{"n": "3", "f": float64(4), "b": "true", "s": "x"}
	if p.Int("n", 0) != 3 || p.Int("f", 0) != 4 || p.Int("missing", 7) != 7 {
		t.Error("Int")
	}
	if !p.Bool("b", false) || p.Bool("missing", false) {
		t.Error("Bool")
	}
	if _, err := p.Required("missing"); err == nil {
		t.Error("Required accepted a missing key")
	}
}

func TestNamedMemberLists(t *testing.T) {
	p := Params(protocol.ParseQueryParams(url.Values{
		"SubnetIds.SubnetIdentifier.1": {"subnet-a"},
		"SubnetIds.SubnetIdentifier.2": {"subnet-b"},
		"Tags.Tag.1.Key":               {"env"},
		"Tags.Tag.1.Value":             {"dev"},
	}))
	if got := p.Strings("SubnetIds"); len(got) != 2 || got[1] != "subnet-b" {
		t.Errorf("SubnetIds = %v", got)
	}
	if got := p.Tags("Tags"); got["env"] != "dev" || len(got) != 1 {
		t.Errorf("Tags = %v", got)
	}
}
