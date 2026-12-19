package console

import (
	"net/http"
	"sort"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdkecr "github.com/aws/aws-sdk-go-v2/service/ecr"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

func (c *Console) ecrRoutes() {
	c.mux.HandleFunc("GET /ecr", c.handle(c.repositories))
	c.mux.HandleFunc("GET /ecr/{name...}", c.handle(c.repository))
}

type repoView struct {
	Object *store.Object
	Spec   model.ECRRepositorySpec
	URI    string
}

func (c *Console) repositories(r *http.Request) (*page, error) {
	objs, err := c.Store.List(model.KindECRRepository)
	if err != nil {
		return nil, err
	}
	uris := map[string]string{}
	if len(objs) > 0 {
		out, err := sdkecr.NewFromConfig(c.awsConfig()).DescribeRepositories(r.Context(), &sdkecr.DescribeRepositoriesInput{})
		if err != nil {
			return nil, err
		}
		for _, repo := range out.Repositories {
			uris[sdkaws.ToString(repo.RepositoryName)] = sdkaws.ToString(repo.RepositoryUri)
		}
	}
	var views []repoView
	for _, o := range objs {
		v := repoView{Object: o, URI: uris[o.ID]}
		o.DecodeSpec(&v.Spec)
		views = append(views, v)
	}
	return &page{Name: "ecr", Title: "ECR repositories", Nav: "ecr", Data: views}, nil
}

type imageView struct {
	Digest string
	Tags   []string
	Size   int64
	Pushed time.Time
}

func (c *Console) repository(r *http.Request) (*page, error) {
	name := r.PathValue("name")
	o, err := c.Store.Get(model.KindECRRepository, name)
	if err != nil {
		return nil, notFound("no repository %s", name)
	}
	client := sdkecr.NewFromConfig(c.awsConfig())
	repos, err := client.DescribeRepositories(r.Context(), &sdkecr.DescribeRepositoriesInput{RepositoryNames: []string{name}})
	if err != nil || len(repos.Repositories) == 0 {
		return nil, notFound("describe %s: %v", name, err)
	}
	out, err := client.DescribeImages(r.Context(), &sdkecr.DescribeImagesInput{RepositoryName: sdkaws.String(name)})
	if err != nil {
		return nil, err
	}
	var images []imageView
	for _, d := range out.ImageDetails {
		images = append(images, imageView{
			Digest: sdkaws.ToString(d.ImageDigest), Tags: d.ImageTags,
			Size: sdkaws.ToInt64(d.ImageSizeInBytes), Pushed: sdkaws.ToTime(d.ImagePushedAt),
		})
	}
	sort.Slice(images, func(i, j int) bool { return images[i].Pushed.After(images[j].Pushed) })
	v := repoView{Object: o, URI: sdkaws.ToString(repos.Repositories[0].RepositoryUri)}
	o.DecodeSpec(&v.Spec)
	return &page{Name: "ecr_repo", Title: "Repository " + name, Nav: "ecr", Data: map[string]any{"R": v, "Images": images}}, nil
}
