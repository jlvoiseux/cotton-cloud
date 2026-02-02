package mappers

import (
	"encoding/base64"
	"fmt"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/core"
	"github.com/jlvoiseux/cotton_cloud/internal/providers/aws/awsutil"
)

type ECRMapper struct{}

func NewECRMapper() *ECRMapper {
	return &ECRMapper{}
}

func (m *ECRMapper) Handle(action string, params map[string]any, store *core.Store, identity *Identity) (any, error) {
	id := &awsutil.AWSIdentity{AccountID: identity.AccountID, Region: identity.Region, Partition: identity.Partition}

	switch action {
	case "CreateRepository":
		return m.createRepository(params, store, id)
	case "DescribeRepositories":
		return m.describeRepositories(params, store, id)
	case "DeleteRepository":
		return m.deleteRepository(params, store, id)
	case "ListTagsForResource":
		return m.listTagsForResource(params, store)
	case "TagResource":
		return m.tagResource(params, store)
	case "GetAuthorizationToken":
		return m.getAuthorizationToken(id)
	default:
		return nil, fmt.Errorf("ECR action not implemented: %s", action)
	}
}

func (m *ECRMapper) createRepository(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["repositoryName"].(string)
	if name == "" {
		return nil, &core.InvalidParameterError{Field: "repositoryName", Message: "repositoryName is required"}
	}

	spec := map[string]any{
		"Name": name,
	}
	if mut, ok := params["imageTagMutability"].(string); ok {
		spec["ImageTagMutability"] = mut
	}

	r, err := store.Create("container-registry", name, spec)
	if err != nil {
		return nil, err
	}

	arn := id.ECRARN(fmt.Sprintf("repository/%s", name))
	store.SetProviderARN(r.URN, "aws", arn)
	store.SetProviderID(r.URN, "aws", name)

	repoURI := fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s", id.AccountID, id.Region, name)

	if tags, ok := params["tags"].([]any); ok && len(tags) > 0 {
		store.SetTags(r.URN, awsutil.ParseECSTags(tags))
	}

	return map[string]any{
		"repository": m.formatRepository(r, arn, repoURI, id),
	}, nil
}

func (m *ECRMapper) describeRepositories(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	var repos []map[string]any

	if names, ok := params["repositoryNames"].([]any); ok && len(names) > 0 {
		for _, n := range names {
			name, _ := n.(string)
			r, err := store.GetByName("container-registry", name)
			if err != nil {
				// Repository not found — return RepositoryNotFoundException
				// which the provider interprets as already-deleted
				return nil, &core.NotFoundError{URN: name}
			}
			arn := r.ProviderARN["aws"]
			repoURI := fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s", id.AccountID, id.Region, name)
			repos = append(repos, m.formatRepository(r, arn, repoURI, id))
		}
	} else {
		for _, r := range store.List("container-registry") {
			name, _ := r.Spec["Name"].(string)
			arn := r.ProviderARN["aws"]
			repoURI := fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s", id.AccountID, id.Region, name)
			repos = append(repos, m.formatRepository(r, arn, repoURI, id))
		}
	}

	return map[string]any{
		"repositories": repos,
	}, nil
}

func (m *ECRMapper) deleteRepository(params map[string]any, store *core.Store, id *awsutil.AWSIdentity) (any, error) {
	name, _ := params["repositoryName"].(string)
	r, err := store.GetByName("container-registry", name)
	if err != nil {
		r, err = store.GetByProviderID("aws", name)
	}
	if err != nil {
		return nil, &core.NotFoundError{URN: name}
	}

	arn := r.ProviderARN["aws"]
	repoURI := fmt.Sprintf("%s.dkr.ecr.%s.amazonaws.com/%s", id.AccountID, id.Region, name)

	if err := store.Delete(r.URN); err != nil {
		return nil, err
	}

	return map[string]any{
		"repository": m.formatRepository(r, arn, repoURI, id),
	}, nil
}

func (m *ECRMapper) listTagsForResource(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["resourceArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, &core.NotFoundError{URN: arn}
	}

	tags, _ := store.GetTags(r.URN)
	return map[string]any{
		"tags": awsutil.FormatECSTags(tags),
	}, nil
}

func (m *ECRMapper) tagResource(params map[string]any, store *core.Store) (any, error) {
	arn, _ := params["resourceArn"].(string)
	r, err := store.GetByProviderARN("aws", arn)
	if err != nil {
		return nil, &core.NotFoundError{URN: arn}
	}

	if tags, ok := params["tags"].([]any); ok {
		store.SetTags(r.URN, awsutil.ParseECSTags(tags))
	}

	return map[string]any{}, nil
}

func (m *ECRMapper) getAuthorizationToken(id *awsutil.AWSIdentity) (any, error) {
	token := base64.StdEncoding.EncodeToString([]byte("AWS:cotton_cloud_password"))
	proxyEndpoint := fmt.Sprintf("https://%s.dkr.ecr.%s.amazonaws.com", id.AccountID, id.Region)
	expiresAt := time.Now().Add(12 * time.Hour).UTC().Format(time.RFC3339)

	return map[string]any{
		"authorizationData": []any{
			map[string]any{
				"authorizationToken": token,
				"expiresAt":          expiresAt,
				"proxyEndpoint":      proxyEndpoint,
			},
		},
	}, nil
}

func (m *ECRMapper) formatRepository(r *core.Resource, arn, repoURI string, id *awsutil.AWSIdentity) map[string]any {
	name, _ := r.Spec["Name"].(string)
	mutability := "MUTABLE"
	if m, ok := r.Spec["ImageTagMutability"].(string); ok {
		mutability = m
	}

	return map[string]any{
		"repositoryArn":      arn,
		"registryId":         id.AccountID,
		"repositoryName":     name,
		"repositoryUri":      repoURI,
		"createdAt":          r.CreatedAt.UTC().Format(time.RFC3339),
		"imageTagMutability": mutability,
		"imageScanningConfiguration": map[string]any{
			"scanOnPush": false,
		},
		"encryptionConfiguration": map[string]any{
			"encryptionType": "AES256",
		},
	}
}
