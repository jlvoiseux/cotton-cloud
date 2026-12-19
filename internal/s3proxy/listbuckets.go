package s3proxy

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"sort"
	"strings"
	"time"
)

// The store answers ListBuckets only with the buckets of the caller's IAM
// identity, and Cotton Cloud runs it without IAM, so its answer is always
// empty. The proxy lists the filer's /buckets directory instead.

type filerListing struct {
	Entries []struct {
		FullPath string    `json:"FullPath"`
		Crtime   time.Time `json:"Crtime"`
		Mode     uint32    `json:"Mode"`
	} `json:"Entries"`
	ShouldDisplayLoadMore bool   `json:"ShouldDisplayLoadMore"`
	LastFileName          string `json:"LastFileName"`
}

// filerBucket is a bucket in the store.
type filerBucket struct {
	Name    string
	Created time.Time
}

const filerDirBit = 1 << 31 // os.ModeDir as the filer encodes it

// listBuckets lists the buckets through the filer at filer (an http URL).
func listBuckets(ctx context.Context, filer string) ([]filerBucket, error) {
	var out []filerBucket
	last := ""
	for {
		url := strings.TrimSuffix(filer, "/") + "/buckets/?limit=1000&lastFileName=" + last
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return nil, err
		}
		var page filerListing
		err = json.NewDecoder(resp.Body).Decode(&page)
		resp.Body.Close()
		if resp.StatusCode == http.StatusNotFound {
			return nil, nil // no bucket created yet
		}
		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("filer: list buckets: %s", resp.Status)
		}
		if err != nil {
			return nil, fmt.Errorf("filer: list buckets: %w", err)
		}
		for _, e := range page.Entries {
			if e.Mode&filerDirBit == 0 {
				continue
			}
			name := e.FullPath[strings.LastIndex(e.FullPath, "/")+1:]
			out = append(out, filerBucket{Name: name, Created: e.Crtime.UTC()})
		}
		if !page.ShouldDisplayLoadMore || page.LastFileName == "" || page.LastFileName == last {
			break
		}
		last = page.LastFileName
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

type listAllMyBucketsResult struct {
	XMLName xml.Name `xml:"http://s3.amazonaws.com/doc/2006-03-01/ ListAllMyBucketsResult"`
	Owner   struct {
		ID          string `xml:"ID"`
		DisplayName string `xml:"DisplayName"`
	} `xml:"Owner"`
	Buckets []listedBucket `xml:"Buckets>Bucket"`
}

type listedBucket struct {
	Name         string `xml:"Name"`
	CreationDate string `xml:"CreationDate"`
}

// serveListBuckets answers ListBuckets (GET / without a bucket).
func serveListBuckets(w http.ResponseWriter, r *http.Request, filer string) {
	buckets, err := listBuckets(r.Context(), filer)
	if err != nil {
		s3Error(w, http.StatusInternalServerError, "InternalError", err.Error(), "/")
		return
	}
	var res listAllMyBucketsResult
	res.Owner.ID, res.Owner.DisplayName = "cotton", "cotton"
	prefix := r.URL.Query().Get("prefix")
	for _, b := range buckets {
		if !strings.HasPrefix(b.Name, prefix) {
			continue
		}
		res.Buckets = append(res.Buckets, listedBucket{Name: b.Name, CreationDate: b.Created.Format("2006-01-02T15:04:05.000Z")})
	}
	body, _ := xml.Marshal(res)
	w.Header().Set("Content-Type", "application/xml")
	w.Write([]byte(xml.Header))
	w.Write(body)
}
