package app

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"time"

	sdkaws "github.com/aws/aws-sdk-go-v2/aws"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/regional"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
	"github.com/jlvoiseux/cotton-cloud/internal/server"
	"github.com/jlvoiseux/cotton-cloud/internal/usage"
)

func (a *App) newUsage() {
	a.Usage = &usage.Sampler{
		Instance: a.Config.Instance, Store: a.Store, Docker: a.Docker,
		Buckets: a.bucketSizes,
		DiskContainer: func() string {
			if _, ok := regional.Endpoint(a.Store, "s3"); ok {
				return a.Regional.ContainerName("s3")
			}
			return ""
		},
		ST1Size: func() int64 {
			if a.Config.VolumesDir == "" {
				return 0
			}
			return usage.DirSize(a.Config.VolumesDir + "/" + a.Config.Instance)
		},
		MinMemory: a.Config.MinVMMemory, MinDisk: a.Config.MinVMDisk,
	}
	a.Orphans = &usage.Orphans{Instance: a.Config.Instance, Store: a.Store, Docker: a.Docker,
		Clusters: a.Clusters, VolumesDir: a.Config.VolumesDir,
		VolumeSizes: func() map[string]int64 { return a.Usage.Report().Volumes }}
}

// s3Client talks to the S3 store through the proxy, which answers
// ListBuckets (the store does not).
func (a *App) s3Client() (*sdks3.Client, bool) {
	if _, ok := regional.Endpoint(a.Store, "s3"); !ok || a.S3Proxy == nil {
		return nil, false
	}
	return sdkclient.S3(a.Config.Region, "http://127.0.0.1:"+portOf(a.S3Proxy.Addr())), true
}

// bucketsEvery is how often buckets are measured: listing every object is
// the costliest measure, and bucket sizes change slowly.
const bucketsEvery = 30 * time.Minute

// bucketSizes sums every bucket's objects, at most every bucketsEvery.
// Only the sampler calls it.
func (a *App) bucketSizes(ctx context.Context) (map[string]int64, error) {
	if a.buckets.sizes != nil && time.Since(a.buckets.at) < bucketsEvery {
		return a.buckets.sizes, nil
	}
	client, ok := a.s3Client()
	if !ok {
		return nil, errors.New("S3 is not up")
	}
	out, err := client.ListBuckets(ctx, &sdks3.ListBucketsInput{})
	if err != nil {
		return nil, err
	}
	sizes := map[string]int64{}
	for _, b := range out.Buckets {
		var total int64
		p := sdks3.NewListObjectsV2Paginator(client, &sdks3.ListObjectsV2Input{Bucket: b.Name})
		for p.HasMorePages() {
			page, err := p.NextPage(ctx)
			if err != nil {
				return nil, err
			}
			for _, o := range page.Contents {
				total += sdkaws.ToInt64(o.Size)
			}
		}
		sizes[sdkaws.ToString(b.Name)] = total
	}
	a.buckets.sizes, a.buckets.at = sizes, time.Now()
	return sizes, nil
}

// usageHandler serves GET /_cotton/usage (the latest report and orphans)
// and PUT /_cotton/budget/{line} ({"target":"40Gi"}).
func (a *App) usageHandler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /_cotton/usage", func(w http.ResponseWriter, r *http.Request) {
		orphans, err := a.Orphans.List(r.Context())
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		server.WriteJSON(w, UsageReport{Report: a.Usage.Report(), Orphans: orphans})
	})
	mux.HandleFunc("PUT /_cotton/budget/{line}", func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Target string `json:"target"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		target, err := model.ParseBytes(body.Target)
		if err == nil {
			err = usage.SetTarget(a.Store, r.PathValue("line"), target)
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	})
	return mux
}

// UsageReport is what /_cotton/usage returns.
type UsageReport struct {
	usage.Report
	Orphans []usage.Orphan
}
