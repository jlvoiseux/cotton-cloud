// Package registry is a minimal client for the OCI distribution API of the
// registry behind ECR: the data plane stays in the registry, Cotton Cloud
// only lists and deletes what ECR's API exposes.
package registry

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Accept lists the manifest types the registry may hold.
var manifestTypes = []string{
	"application/vnd.oci.image.index.v1+json",
	"application/vnd.oci.image.manifest.v1+json",
	"application/vnd.docker.distribution.manifest.list.v2+json",
	"application/vnd.docker.distribution.manifest.v2+json",
}

// Image is a tagged manifest.
type Image struct {
	Tag       string
	Digest    string
	MediaType string
	// Size is the manifest's layers and config, as ECR's imageSizeInBytes;
	// 0 for an index (multi-platform image).
	Size int64
	// Children are the manifests an index holds, one per platform.
	Children []string
}

type Client struct {
	// Endpoint returns the registry's base URL from the Mac, or "" while it
	// is not running.
	Endpoint func() string
	HTTP     *http.Client
}

func New(endpoint func() string) *Client {
	return &Client{Endpoint: endpoint, HTTP: &http.Client{Timeout: 30 * time.Second}}
}

var ErrUnavailable = fmt.Errorf("the registry is not running yet")

func (c *Client) do(ctx context.Context, method, path string) (*http.Response, error) {
	base := c.Endpoint()
	if base == "" {
		return nil, ErrUnavailable
	}
	req, err := http.NewRequestWithContext(ctx, method, base+path, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", strings.Join(manifestTypes, ", "))
	return c.HTTP.Do(req)
}

// Tags lists a repository's tags; none when it has never been pushed to.
func (c *Client) Tags(ctx context.Context, repo string) ([]string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v2/"+repo+"/tags/list")
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry: list tags of %s: %s", repo, resp.Status)
	}
	var out struct {
		Tags []string `json:"tags"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, err
	}
	return out.Tags, nil
}

// Images describes every tag of a repository.
func (c *Client) Images(ctx context.Context, repo string) ([]Image, error) {
	tags, err := c.Tags(ctx, repo)
	if err != nil {
		return nil, err
	}
	var out []Image
	for _, tag := range tags {
		img, err := c.Image(ctx, repo, tag)
		if err != nil {
			return nil, err
		}
		if img != nil {
			out = append(out, *img)
		}
	}
	return out, nil
}

// Image describes one tag or digest; nil when it does not exist.
func (c *Client) Image(ctx context.Context, repo, ref string) (*Image, error) {
	resp, err := c.do(ctx, http.MethodGet, "/v2/"+repo+"/manifests/"+url.PathEscape(ref))
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode == http.StatusNotFound {
		return nil, nil
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("registry: manifest %s:%s: %s", repo, ref, resp.Status)
	}
	var m struct {
		Config struct {
			Size int64 `json:"size"`
		} `json:"config"`
		Layers []struct {
			Size int64 `json:"size"`
		} `json:"layers"`
		Manifests []struct {
			Digest string `json:"digest"`
		} `json:"manifests"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&m); err != nil {
		return nil, err
	}
	img := &Image{Digest: resp.Header.Get("Docker-Content-Digest"), MediaType: resp.Header.Get("Content-Type")}
	if !strings.HasPrefix(ref, "sha256:") {
		img.Tag = ref
	}
	img.Size = m.Config.Size
	for _, l := range m.Layers {
		img.Size += l.Size
	}
	for _, child := range m.Manifests {
		img.Children = append(img.Children, child.Digest)
	}
	return img, nil
}

// Created is when an image was built: its config's "created" time, or an
// index's first image's. Zero for a config without one.
func (c *Client) Created(ctx context.Context, repo, digest string) (time.Time, error) {
	var m struct {
		Config struct {
			Digest string `json:"digest"`
		} `json:"config"`
		Manifests []struct {
			Digest string `json:"digest"`
		} `json:"manifests"`
	}
	if err := c.getJSON(ctx, "/v2/"+repo+"/manifests/"+digest, &m); err != nil {
		return time.Time{}, err
	}
	if len(m.Manifests) > 0 {
		return c.Created(ctx, repo, m.Manifests[0].Digest)
	}
	if m.Config.Digest == "" {
		return time.Time{}, nil
	}
	var cfg struct {
		Created time.Time `json:"created"`
	}
	err := c.getJSON(ctx, "/v2/"+repo+"/blobs/"+m.Config.Digest, &cfg)
	return cfg.Created, err
}

func (c *Client) getJSON(ctx context.Context, path string, v any) error {
	resp, err := c.do(ctx, http.MethodGet, path)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("registry: GET %s: %s", path, resp.Status)
	}
	return json.NewDecoder(resp.Body).Decode(v)
}

// Delete removes images by digest (and so every tag pointing at them). An
// index goes with its children, which would keep their blobs forever,
// except those another image uses: a tagged one, or one of known (the
// registry does not list untagged images).
// Blobs stay until the registry's garbage collection runs.
func (c *Client) Delete(ctx context.Context, repo string, digests, known []string) error {
	if len(digests) == 0 {
		return nil
	}
	others, err := c.Images(ctx, repo)
	if err != nil {
		return err
	}
	for _, d := range known {
		img, err := c.Image(ctx, repo, d)
		if err != nil {
			return err
		}
		if img != nil {
			others = append(others, *img)
		}
	}
	used := map[string]bool{}
	for _, img := range others {
		if !slices.Contains(digests, img.Digest) {
			used[img.Digest] = true
			for _, child := range img.Children {
				used[child] = true
			}
		}
	}
	for _, d := range digests {
		img, err := c.Image(ctx, repo, d)
		if err != nil {
			return err
		}
		if img == nil {
			continue
		}
		// The index last: a delete cut short finds its children again.
		for _, m := range append(img.Children, d) {
			if used[m] {
				continue
			}
			if err := c.deleteManifest(ctx, repo, m); err != nil {
				return err
			}
		}
	}
	return nil
}

func (c *Client) deleteManifest(ctx context.Context, repo, digest string) error {
	resp, err := c.do(ctx, http.MethodDelete, "/v2/"+repo+"/manifests/"+digest)
	if err != nil {
		return err
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusAccepted && resp.StatusCode != http.StatusNotFound {
		return fmt.Errorf("registry: delete %s@%s: %s", repo, digest, resp.Status)
	}
	return nil
}

// Port is the port of a base URL, for repository URIs.
func Port(base string) string {
	u, err := url.Parse(base)
	if err != nil {
		return ""
	}
	if _, err := strconv.Atoi(u.Port()); err != nil {
		return ""
	}
	return u.Port()
}
