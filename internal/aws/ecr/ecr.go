// Package ecr serves the ECR API (JSON protocol). Repositories are records;
// images live in the regional registry (registry.cotton.internal), which
// every cluster uses as a mirror. Pushes and pulls never go through here.
package ecr

import (
	"cmp"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
	"github.com/jlvoiseux/cotton-cloud/internal/aws"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/registry"
	"github.com/jlvoiseux/cotton-cloud/internal/retention"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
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
			fmt.Sprintf("no repository %s in registry %s", name, s.id.AccountID))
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
		return nil, invalid("repositoryName must match " + repoName.String())
	}
	spec := model.ECRRepositorySpec{
		ARN:                s.id.ARN("ecr", "repository/"+name),
		ImageTagMutability: "MUTABLE",
		ScanOnPush:         p.Map("imageScanningConfiguration").Bool("scanOnPush", false),
		EncryptionType:     "AES256",
		CreatedAt:          float64(time.Now().Unix()),
	}
	if v := p.String("imageTagMutability"); v != "" {
		if err := checkMutability(v); err != nil {
			return nil, err
		}
		spec.ImageTagMutability = v
	}
	if len(p.List("imageTagMutabilityExclusionFilters")) > 0 {
		return nil, aws.NotImplemented("ecr", "CreateRepository with imageTagMutabilityExclusionFilters")
	}
	if e := p.Map("encryptionConfiguration"); e.String("encryptionType") != "" {
		spec.EncryptionType = e.String("encryptionType")
		spec.KMSKey = e.String("kmsKey")
	}
	o, err := s.store.Create(model.KindECRRepository, name, "", spec, p.Tags("tags"))
	if err != nil {
		if apierr.IsAlreadyExists(err) {
			return nil, ecrError("RepositoryAlreadyExistsException",
				fmt.Sprintf("registry %[2]s has a repository %[1]s already", name, s.id.AccountID))
		}
		return nil, err
	}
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
	force := p.Bool("force", false)
	images, err := s.registry.Images(ctx, o.ID)
	switch {
	case errors.Is(err, registry.ErrUnavailable) && force:
		// Its images stay in the registry's storage: a later push to
		// a repository of that name sees them.
		images = nil
	case err != nil:
		return nil, s.registryError(err)
	case len(images) > 0 && !force:
		return nil, ecrError("RepositoryNotEmptyException",
			fmt.Sprintf("repository %s in registry %s holds images: delete them first, or force", o.ID, s.id.AccountID))
	}
	if len(images) > 0 {
		digests := knownDigests(o)
		for _, img := range images {
			digests = append(digests, img.Digest)
		}
		slices.Sort(digests)
		if err := s.registry.Delete(ctx, o.ID, slices.Compact(digests), nil); err != nil {
			return nil, err
		}
	}
	if force {
		if err := retention.MarkGCPending(s.store); err != nil {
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

// registryError reports a registry that is not running as ECR does a
// transient failure.
func (s *service) registryError(err error) error {
	if errors.Is(err, registry.ErrUnavailable) {
		return ecrError("ServerException", "the registry is not running yet; retry")
	}
	return err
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

func checkMutability(v string) error {
	if v != "MUTABLE" && v != immutable {
		return invalid("imageTagMutability must be MUTABLE or IMMUTABLE")
	}
	return nil
}

const immutable = "IMMUTABLE"

// Immutable reports whether a repository's tags are, for the registry's
// front. A repository ECR does not know takes any push.
func Immutable(st *store.Store) func(repo string) (bool, error) {
	return func(repo string) (bool, error) {
		o, err := st.Get(model.KindECRRepository, repo)
		if apierr.IsNotFound(err) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		var spec model.ECRRepositorySpec
		err = o.DecodeSpec(&spec)
		return spec.ImageTagMutability == immutable, err
	}
}

func (s *service) putImageTagMutability(ctx context.Context, p aws.Params) (any, error) {
	v, err := p.Required("imageTagMutability")
	if err != nil {
		return nil, err
	}
	if err := checkMutability(v); err != nil {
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
		return nil, invalid("not a repository ARN: " + arn)
	}
	o, _, err := s.get(aws.Params{"repositoryName": name})
	return o, err
}

func (s *service) listTags(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.byARN(p)
	if err != nil {
		return nil, err
	}
	return map[string]any{"tags": aws.SortedTags(o.Tags)}, nil
}

func (s *service) tagResource(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.byARN(p)
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateTags(o.Kind, o.ID, p.Tags("tags"), nil)
	return nil, err
}

func (s *service) untagResource(ctx context.Context, p aws.Params) (any, error) {
	o, err := s.byARN(p)
	if err != nil {
		return nil, err
	}
	_, err = s.store.UpdateTags(o.Kind, o.ID, nil, p.Strings("tagKeys"))
	return nil, err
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

// --- lifecycle policies, applied by internal/retention ---

func (s *service) putLifecyclePolicy(ctx context.Context, p aws.Params) (any, error) {
	text, err := p.Required("lifecyclePolicyText")
	if err != nil {
		return nil, err
	}
	if _, err := retention.ParsePolicy(text); err != nil {
		return nil, ecrError("InvalidParameterException", "lifecycle policy: "+err.Error())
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
			fmt.Sprintf("repository %s in registry %s has no lifecycle policy", o.ID, s.id.AccountID))
	}
	return map[string]any{"registryId": s.id.AccountID, "repositoryName": o.ID, "lifecyclePolicyText": spec.LifecyclePolicy}, nil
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

// knownDigests are the images of a repository the retention runner knows,
// tagged or not: the registry lists only tags.
func knownDigests(o *store.Object) []string {
	var known retention.ECRStatus
	o.DecodeStatus(&known)
	return slices.Collect(maps.Keys(known.Images))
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
			failures = append(failures, map[string]any{"imageId": id, "failureCode": "ImageNotFound", "failureReason": "no such image"})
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
		return nil, s.registryError(err)
	}
	sel, failures := selected(p, byDigest, digests)
	if len(failures) > 0 {
		return nil, ecrError("ImageNotFoundException", "the repository has no such image")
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
		return nil, s.registryError(err)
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
	if len(p.List("imageIds")) == 0 {
		return nil, invalid("imageIds is required")
	}
	byDigest, digests, err := s.imagesByDigest(ctx, o.ID)
	if err != nil {
		return nil, s.registryError(err)
	}
	sel, failures := selected(p, byDigest, digests)
	slices.Sort(sel)
	sel = slices.Compact(sel)
	// The registry deletes manifests, not tags: one tag of an image with
	// others is refused rather than deleting them all.
	named := map[string]bool{}
	for _, id := range p.List("imageIds") {
		named[cmp.Or(id.String("imageDigest"), id.String("imageTag"))] = true
	}
	sel = slices.DeleteFunc(sel, func(d string) bool {
		for _, img := range byDigest[d] {
			if !named[d] && !named[img.Tag] {
				failures = append(failures, map[string]any{"imageId": map[string]string{"imageDigest": d}, "failureCode": "InvalidImageTag",
					"failureReason": "the image has other tags (" + img.Tag + "): Cotton Cloud deletes whole images; name its digest, or every tag"})
				return true
			}
		}
		return false
	})
	if err := s.registry.Delete(ctx, o.ID, sel, knownDigests(o)); err != nil {
		return nil, err
	}
	deleted := []map[string]string{}
	for _, d := range sel {
		for _, img := range byDigest[d] {
			deleted = append(deleted, map[string]string{"imageDigest": d, "imageTag": img.Tag})
		}
	}
	if len(deleted) > 0 {
		if err := retention.MarkGCPending(s.store); err != nil {
			return nil, err
		}
	}
	if failures == nil {
		failures = []map[string]any{}
	}
	return map[string]any{"imageIds": deleted, "failures": failures}, nil
}
