// Package ecr serves the ECR API (JSON protocol). Repositories are records;
// images live in the regional registry (registry.cotton.internal), which
// every cluster uses as a mirror. Pushes and pulls never go through here.
package ecr

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton_cloud/internal/apierr"
	"github.com/jlvoiseux/cotton_cloud/internal/aws"
	"github.com/jlvoiseux/cotton_cloud/internal/model"
	"github.com/jlvoiseux/cotton_cloud/internal/registry"
	"github.com/jlvoiseux/cotton_cloud/internal/retention"
	"github.com/jlvoiseux/cotton_cloud/internal/store"
)

var codes = aws.ErrorCodes{
	NotFound: "RepositoryNotFoundException", NotFoundStatus: http.StatusBadRequest,
	AlreadyExists:    "RepositoryAlreadyExistsException",
	InvalidParameter: "InvalidParameterException",
}

type service struct {
	id       aws.Identity
	store    *store.Store
	registry *registry.Client
	// host is the registry as the Mac and pods name it (127.0.0.1:<port>),
	// "" while unknown.
	host func() string
}

// New serves ECR. host returns the registry's address for repository URIs.
func New(id aws.Identity, st *store.Store, reg *registry.Client, host func() string) *aws.JSONService {
	s := &service{id: id, store: st, registry: reg, host: host}
	return &aws.JSONService{Name: "ecr", Codes: codes, Actions: map[string]aws.Action{
		"CreateRepository":              s.createRepository,
		"DescribeRepositories":          s.describeRepositories,
		"DeleteRepository":              s.deleteRepository,
		"PutImageTagMutability":         s.putImageTagMutability,
		"PutImageScanningConfiguration": s.putImageScanningConfiguration,
		"ListTagsForResource":           s.listTags,
		"TagResource":                   s.tagResource,
		"UntagResource":                 s.untagResource,
		"GetAuthorizationToken":         s.getAuthorizationToken,
		"PutLifecyclePolicy":            s.putLifecyclePolicy,
		"GetLifecyclePolicy":            s.getLifecyclePolicy,
		"DeleteLifecyclePolicy":         s.deleteLifecyclePolicy,
		"SetRepositoryPolicy":           s.setRepositoryPolicy,
		"GetRepositoryPolicy":           s.getRepositoryPolicy,
		"DeleteRepositoryPolicy":        s.deleteRepositoryPolicy,
		"DescribeImages":                s.describeImages,
		"ListImages":                    s.listImages,
		"BatchDeleteImage":              s.batchDeleteImage,
	}}
}

func ecrError(code, msg string) error {
	return &aws.Error{Code: code, Message: msg, Status: http.StatusBadRequest}
}

func invalid(msg string) error { return ecrError("InvalidParameterException", msg) }

var repoName = regexp.MustCompile(`^(?:[a-z0-9]+(?:[._-][a-z0-9]+)*/)*[a-z0-9]+(?:[._-][a-z0-9]+)*$`)

func (s *service) get(p aws.Params) (*store.Object, model.ECRRepositorySpec, error) {
	var spec model.ECRRepositorySpec
	name, err := p.Required("repositoryName")
	if err != nil {
		return nil, spec, err
	}
	o, err := s.store.Get(model.KindECRRepository, name)
	if err != nil {
		return nil, spec, ecrError("RepositoryNotFoundException",
			fmt.Sprintf("The repository with name '%s' does not exist in the registry with id '%s'", name, s.id.AccountID))
	}
	o.DecodeSpec(&spec)
	return o, spec, nil
}

func (s *service) repository(o *store.Object) (map[string]any, error) {
	var spec model.ECRRepositorySpec
	o.DecodeSpec(&spec)
	host := s.host()
	if host == "" {
		return nil, ecrError("ServerException", "the registry is not running yet; retry")
	}
	enc := map[string]any{"encryptionType": spec.EncryptionType}
	if spec.KMSKey != "" {
		enc["kmsKey"] = spec.KMSKey
	}
	return map[string]any{
		"repositoryArn":              spec.ARN,
		"registryId":                 s.id.AccountID,
		"repositoryName":             o.ID,
		"repositoryUri":              host + "/" + o.ID,
		"createdAt":                  spec.CreatedAt,
		"imageTagMutability":         spec.ImageTagMutability,
		"imageScanningConfiguration": map[string]any{"scanOnPush": spec.ScanOnPush},
		"encryptionConfiguration":    enc,
	}, nil
}

func (s *service) createRepository(ctx context.Context, p aws.Params) (any, error) {
	name, err := p.Required("repositoryName")
	if err != nil {
		return nil, err
	}
	if len(name) < 2 || len(name) > 256 || !repoName.MatchString(name) {
		return nil, invalid("Invalid parameter at 'repositoryName' failed to satisfy constraint: 'must satisfy regular expression " + repoName.String() + "'")
	}
	spec := model.ECRRepositorySpec{
		ARN:                s.id.ARN("ecr", "repository/"+name),
		ImageTagMutability: "MUTABLE",
		ScanOnPush:         p.Map("imageScanningConfiguration").Bool("scanOnPush", false),
		EncryptionType:     "AES256",
		CreatedAt:          float64(time.Now().Unix()),
	}
	if v := p.String("imageTagMutability"); v != "" {
		spec.ImageTagMutability = v
	}
	if len(p.List("imageTagMutabilityExclusionFilters")) > 0 {
		return nil, &apierr.NotImplementedError{Service: "ecr", Operation: "CreateRepository with imageTagMutabilityExclusionFilters"}
	}
	if e := p.Map("encryptionConfiguration"); e.String("encryptionType") != "" {
		spec.EncryptionType = e.String("encryptionType")
		spec.KMSKey = e.String("kmsKey")
	}
	if _, err := s.store.Create(model.KindECRRepository, name, "", spec, p.Tags("tags")); err != nil {
		var ae *apierr.AlreadyExistsError
		if errors.As(err, &ae) {
			return nil, ecrError("RepositoryAlreadyExistsException",
				fmt.Sprintf("The repository with name '%s' already exists in the registry with id '%s'", name, s.id.AccountID))
		}
		return nil, err
	}
	o, _ := s.store.Get(model.KindECRRepository, name)
	repo, err := s.repository(o)
	if err != nil {
		return nil, err
	}
	return map[string]any{"repository": repo}, nil
}

func (s *service) describeRepositories(ctx context.Context, p aws.Params) (any, error) {
	var objs []*store.Object
	if names := p.Strings("repositoryNames"); len(names) > 0 {
		for _, name := range names {
			o, _, err := s.get(aws.Params{"repositoryName": name})
			if err != nil {
				return nil, err
			}
			objs = append(objs, o)
		}
	} else {
		all, err := s.store.List(model.KindECRRepository)
		if err != nil {
			return nil, err
		}
		objs = all
	}
	repos := []map[string]any{}
	for _, o := range objs {
		r, err := s.repository(o)
		if err != nil {
			return nil, err
		}
		repos = append(repos, r)
	}
	return map[string]any{"repositories": repos}, nil
}

func (s *service) deleteRepository(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.get(p)
	if err != nil {
		return nil, err
	}
	images, err := s.registry.Images(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	if len(images) > 0 && !p.Bool("force", false) {
		return nil, ecrError("RepositoryNotEmptyException",
			fmt.Sprintf("The repository with name '%s' in registry with id '%s' cannot be deleted because it still contains images", o.ID, s.id.AccountID))
	}
	for _, img := range images {
		if err := s.registry.Delete(ctx, o.ID, img.Digest); err != nil {
			return nil, err
		}
	}
	repo, err := s.repository(o)
	if err != nil {
		return nil, err
	}
	if err := s.store.Remove(o.Kind, o.ID); err != nil {
		return nil, err
	}
	return map[string]any{"repository": repo}, nil
}

func (s *service) update(p aws.Params, change func(*model.ECRRepositorySpec)) (*store.Object, model.ECRRepositorySpec, error) {
	o, spec, err := s.get(p)
	if err != nil {
		return nil, spec, err
	}
	change(&spec)
	if err := s.store.UpdateSpec(o.Kind, o.ID, spec); err != nil {
		return nil, spec, err
	}
	return o, spec, nil
}

func (s *service) putImageTagMutability(ctx context.Context, p aws.Params) (any, error) {
	v, err := p.Required("imageTagMutability")
	if err != nil {
		return nil, err
	}
	o, spec, err := s.update(p, func(spec *model.ECRRepositorySpec) { spec.ImageTagMutability = v })
	if err != nil {
		return nil, err
	}
	return map[string]any{"registryId": s.id.AccountID, "repositoryName": o.ID, "imageTagMutability": spec.ImageTagMutability}, nil
}

func (s *service) putImageScanningConfiguration(ctx context.Context, p aws.Params) (any, error) {
	scan := p.Map("imageScanningConfiguration").Bool("scanOnPush", false)
	o, _, err := s.update(p, func(spec *model.ECRRepositorySpec) { spec.ScanOnPush = scan })
	if err != nil {
		return nil, err
	}
	return map[string]any{"registryId": s.id.AccountID, "repositoryName": o.ID,
		"imageScanningConfiguration": map[string]any{"scanOnPush": scan}}, nil
}

// --- tags ---

func (s *service) byARN(p aws.Params) (*store.Object, error) {
	arn, err := p.Required("resourceArn")
	if err != nil {
		return nil, err
	}
	name, ok := strings.CutPrefix(arn, s.id.ARN("ecr", "repository/"))
	if !ok {
		return nil, invalid("Invalid parameter at 'resourceArn': " + arn)
	}
	o, _, err := s.get(aws.Params{"repositoryName": name})
	return o, err
}

func (s *service) listTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.byARN(p)
	if err != nil {
		return nil, err
	}
	keys := make([]string, 0, len(o.Tags))
	for k := range o.Tags {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	tags := []map[string]string{}
	for _, k := range keys {
		tags = append(tags, map[string]string{"Key": k, "Value": o.Tags[k]})
	}
	return map[string]any{"tags": tags}, nil
}

func (s *service) tagResource(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.byARN(p)
	if err != nil {
		return nil, err
	}
	if o.Tags == nil {
		o.Tags = map[string]string{}
	}
	for k, v := range p.Tags("tags") {
		o.Tags[k] = v
	}
	return nil, s.store.SetTags(o.Kind, o.ID, o.Tags)
}

func (s *service) untagResource(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.byARN(p)
	if err != nil {
		return nil, err
	}
	for _, k := range p.Strings("tagKeys") {
		delete(o.Tags, k)
	}
	return nil, s.store.SetTags(o.Kind, o.ID, o.Tags)
}

// GetAuthorizationToken returns a token the registry accepts: it has no
// authentication, so any credentials do.
func (s *service) getAuthorizationToken(ctx context.Context, p aws.Params) (any, error) {
	host := s.host()
	if host == "" {
		return nil, ecrError("ServerException", "the registry is not running yet; retry")
	}
	return map[string]any{"authorizationData": []map[string]any{{
		"authorizationToken": base64.StdEncoding.EncodeToString([]byte("AWS:cotton")),
		"expiresAt":          float64(time.Now().Add(12 * time.Hour).Unix()),
		"proxyEndpoint":      "http://" + host,
	}}}, nil
}

// --- policies: kept, not enforced ---

func (s *service) putLifecyclePolicy(ctx context.Context, p aws.Params) (any, error) {
	text, err := p.Required("lifecyclePolicyText")
	if err != nil {
		return nil, err
	}
	if _, err := retention.ParsePolicy(text); err != nil {
		return nil, ecrError("InvalidParameterException", "Invalid parameter at 'LifecyclePolicyText' failed to satisfy constraint: "+err.Error())
	}
	o, _, err := s.update(p, func(spec *model.ECRRepositorySpec) { spec.LifecyclePolicy = text })
	if err != nil {
		return nil, err
	}
	return map[string]any{"registryId": s.id.AccountID, "repositoryName": o.ID, "lifecyclePolicyText": text}, nil
}

func (s *service) getLifecyclePolicy(ctx context.Context, p aws.Params) (any, error) {
	o, spec, err := s.get(p)
	if err != nil {
		return nil, err
	}
	if spec.LifecyclePolicy == "" {
		return nil, ecrError("LifecyclePolicyNotFoundException",
			fmt.Sprintf("Lifecycle policy does not exist for the repository with name '%s' in the registry with id '%s'", o.ID, s.id.AccountID))
	}
	return map[string]any{"registryId": s.id.AccountID, "repositoryName": o.ID, "lifecyclePolicyText": spec.LifecyclePolicy,
		"lastEvaluatedAt": spec.CreatedAt}, nil
}

func (s *service) deleteLifecyclePolicy(ctx context.Context, p aws.Params) (any, error) {
	out, err := s.getLifecyclePolicy(ctx, p)
	if err != nil {
		return nil, err
	}
	if _, _, err := s.update(p, func(spec *model.ECRRepositorySpec) { spec.LifecyclePolicy = "" }); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *service) setRepositoryPolicy(ctx context.Context, p aws.Params) (any, error) {
	text, err := p.Required("policyText")
	if err != nil {
		return nil, err
	}
	o, _, err := s.update(p, func(spec *model.ECRRepositorySpec) { spec.RepositoryPolicy = text })
	if err != nil {
		return nil, err
	}
	return map[string]any{"registryId": s.id.AccountID, "repositoryName": o.ID, "policyText": text}, nil
}

func (s *service) getRepositoryPolicy(ctx context.Context, p aws.Params) (any, error) {
	o, spec, err := s.get(p)
	if err != nil {
		return nil, err
	}
	if spec.RepositoryPolicy == "" {
		return nil, ecrError("RepositoryPolicyNotFoundException",
			fmt.Sprintf("Repository policy does not exist for the repository with name '%s' in the registry with id '%s'", o.ID, s.id.AccountID))
	}
	return map[string]any{"registryId": s.id.AccountID, "repositoryName": o.ID, "policyText": spec.RepositoryPolicy}, nil
}

func (s *service) deleteRepositoryPolicy(ctx context.Context, p aws.Params) (any, error) {
	out, err := s.getRepositoryPolicy(ctx, p)
	if err != nil {
		return nil, err
	}
	if _, _, err := s.update(p, func(spec *model.ECRRepositorySpec) { spec.RepositoryPolicy = "" }); err != nil {
		return nil, err
	}
	return out, nil
}

// --- images, read from the registry ---

// imagesByDigest groups a repository's tags by manifest.
func (s *service) imagesByDigest(ctx context.Context, repo string) (map[string][]registry.Image, []string, error) {
	images, err := s.registry.Images(ctx, repo)
	if err != nil {
		return nil, nil, err
	}
	byDigest := map[string][]registry.Image{}
	var digests []string
	for _, img := range images {
		if _, ok := byDigest[img.Digest]; !ok {
			digests = append(digests, img.Digest)
		}
		byDigest[img.Digest] = append(byDigest[img.Digest], img)
	}
	sort.Strings(digests)
	return byDigest, digests, nil
}

// selected filters digests by imageIds (tags or digests), if any.
func selected(p aws.Params, byDigest map[string][]registry.Image, digests []string) ([]string, []map[string]any) {
	ids := p.List("imageIds")
	if len(ids) == 0 {
		return digests, nil
	}
	var out []string
	var failures []map[string]any
	for _, id := range ids {
		found := ""
		for _, d := range digests {
			if id.String("imageDigest") == d {
				found = d
			}
			for _, img := range byDigest[d] {
				if t := id.String("imageTag"); t != "" && img.Tag == t {
					found = d
				}
			}
		}
		if found == "" {
			failures = append(failures, map[string]any{"imageId": id, "failureCode": "ImageNotFound", "failureReason": "Requested image not found"})
			continue
		}
		out = append(out, found)
	}
	return out, failures
}

func tagsOf(imgs []registry.Image) []string {
	tags := []string{}
	for _, img := range imgs {
		if img.Tag != "" {
			tags = append(tags, img.Tag)
		}
	}
	sort.Strings(tags)
	return tags
}

func (s *service) describeImages(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.get(p)
	if err != nil {
		return nil, err
	}
	byDigest, digests, err := s.imagesByDigest(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	sel, failures := selected(p, byDigest, digests)
	if len(failures) > 0 {
		return nil, ecrError("ImageNotFoundException", "The image requested does not exist in the specified repository.")
	}
	var known retention.ECRStatus
	o.DecodeStatus(&known)
	details := []map[string]any{}
	for _, d := range sel {
		imgs := byDigest[d]
		detail := map[string]any{
			"registryId":             s.id.AccountID,
			"repositoryName":         o.ID,
			"imageDigest":            d,
			"imageTags":              tagsOf(imgs),
			"imageSizeInBytes":       imgs[0].Size,
			"imageManifestMediaType": imgs[0].MediaType,
		}
		if img, ok := known.Images[d]; ok {
			detail["imagePushedAt"] = float64(img.PushedAt.Unix())
		}
		details = append(details, detail)
	}
	return map[string]any{"imageDetails": details}, nil
}

func (s *service) listImages(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.get(p)
	if err != nil {
		return nil, err
	}
	images, err := s.registry.Images(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	ids := []map[string]string{}
	for _, img := range images {
		ids = append(ids, map[string]string{"imageDigest": img.Digest, "imageTag": img.Tag})
	}
	return map[string]any{"imageIds": ids}, nil
}

func (s *service) batchDeleteImage(ctx context.Context, p aws.Params) (any, error) {
	o, _, err := s.get(p)
	if err != nil {
		return nil, err
	}
	byDigest, digests, err := s.imagesByDigest(ctx, o.ID)
	if err != nil {
		return nil, err
	}
	sel, failures := selected(p, byDigest, digests)
	// The registry deletes manifests, not tags: deleting one tag of an
	// image with several would delete them all.
	deleted := []map[string]string{}
	for _, d := range sel {
		if err := s.registry.Delete(ctx, o.ID, d); err != nil {
			return nil, err
		}
		for _, img := range byDigest[d] {
			deleted = append(deleted, map[string]string{"imageDigest": d, "imageTag": img.Tag})
		}
	}
	if failures == nil {
		failures = []map[string]any{}
	}
	return map[string]any{"imageIds": deleted, "failures": failures}, nil
}
