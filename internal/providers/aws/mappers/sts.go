package mappers

import (
	"encoding/xml"
	"fmt"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
)

type STSMapper struct{}

func NewSTSMapper() *STSMapper {
	return &STSMapper{}
}

func (m *STSMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	switch action {
	case "GetCallerIdentity":
		return m.getCallerIdentity(identity)
	default:
		return nil, fmt.Errorf("STS action not implemented: %s", action)
	}
}

type GetCallerIdentityResult struct {
	XMLName xml.Name `xml:"GetCallerIdentityResult"`
	Account string   `xml:"Account"`
	Arn     string   `xml:"Arn"`
	UserId  string   `xml:"UserId"`
}

func (m *STSMapper) getCallerIdentity(identity *Identity) (*GetCallerIdentityResult, error) {
	return &GetCallerIdentityResult{
		Account: identity.AccountID,
		Arn:     fmt.Sprintf("arn:%s:iam::%s:root", identity.Partition, identity.AccountID),
		UserId:  identity.AccountID,
	}, nil
}
