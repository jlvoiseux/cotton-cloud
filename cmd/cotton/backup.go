package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	sdkrds "github.com/aws/aws-sdk-go-v2/service/rds"
	sdks3 "github.com/aws/aws-sdk-go-v2/service/s3"

	"github.com/jlvoiseux/cotton-cloud/internal/app"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/sdkclient"
)

// A backup folder holds:
//
//	manifest.json                       when, what
//	s3/<bucket>/<key>                   every object
//	databases/<kind>/<id>.json, .dump   a snapshot of every database
//
// It lives on the Mac's file system, outside the Docker VM, so it
// survives a VM reset. cotton restore puts the objects back and imports
// the snapshots, which databases are then restored from (Tofu's
// snapshot_identifier, or RestoreDBInstanceFromDBSnapshot).

type manifest struct {
	Time      time.Time `json:"time"`
	Buckets   []string  `json:"buckets"`
	Snapshots []string  `json:"snapshots"`
}

type clients struct {
	api string
	cfg app.Config
	s3  *sdks3.Client
	rds *sdkrds.Client
}

func connect(cfg app.Config) (*clients, error) {
	e, err := fetchEndpoints(cfg)
	if err != nil {
		return nil, err
	}
	s3, ok := e.Services["s3"]
	if !ok || !s3.Ready {
		return nil, fmt.Errorf("S3 is not ready")
	}
	return &clients{
		api: e.API.Host,
		cfg: cfg,
		s3:  sdkclient.S3(cfg.Region, s3.Host),
		rds: sdkrds.NewFromConfig(sdkclient.Config(cfg.Region, e.API.Host)),
	}, nil
}

func splitDir(cmd string, args []string) (string, []string, error) {
	if len(args) == 0 || args[0] == "" || args[0][0] == '-' {
		return "", nil, fmt.Errorf("usage: cotton %s DIR [flags]", cmd)
	}
	return args[0], args[1:], nil
}

func backup(args []string) error {
	dir, rest, err := splitDir("backup", args)
	if err != nil {
		return err
	}
	cfg, err := app.ParseFlags("backup", rest)
	if err != nil {
		return err
	}
	c, err := connect(cfg)
	if err != nil {
		return err
	}
	// Only a folder that is a backup already is cleaned of stale objects.
	_, err = os.Stat(filepath.Join(dir, "manifest.json"))
	again := err == nil
	ctx := context.Background()
	m := manifest{Time: time.Now().UTC()}
	stamp := m.Time.Format("20060102-150405")

	// Databases: a manual snapshot of each, then its dump.
	var taken []string
	instances, err := c.rds.DescribeDBInstances(ctx, &sdkrds.DescribeDBInstancesInput{})
	if err != nil {
		return err
	}
	for _, db := range instances.DBInstances {
		if db.DBClusterIdentifier != nil || *db.DBInstanceStatus == "deleting" {
			continue
		}
		id := "cotton-backup-" + stamp + "-" + *db.DBInstanceIdentifier
		if _, err := c.rds.CreateDBSnapshot(ctx, &sdkrds.CreateDBSnapshotInput{DBInstanceIdentifier: db.DBInstanceIdentifier, DBSnapshotIdentifier: &id}); err != nil {
			return err
		}
		taken = append(taken, model.KindDBSnapshot+"/"+id)
	}
	clusters, err := c.rds.DescribeDBClusters(ctx, &sdkrds.DescribeDBClustersInput{})
	if err != nil {
		return err
	}
	for _, cl := range clusters.DBClusters {
		if *cl.Status == "deleting" {
			continue
		}
		id := "cotton-backup-" + stamp + "-" + *cl.DBClusterIdentifier
		if _, err := c.rds.CreateDBClusterSnapshot(ctx, &sdkrds.CreateDBClusterSnapshotInput{DBClusterIdentifier: cl.DBClusterIdentifier, DBClusterSnapshotIdentifier: &id}); err != nil {
			return err
		}
		taken = append(taken, model.KindDBClusterSnapshot+"/"+id)
	}
	for _, key := range taken {
		if err := c.downloadSnapshot(ctx, key, filepath.Join(dir, "databases")); err != nil {
			return err
		}
		m.Snapshots = append(m.Snapshots, key)
		fmt.Println("database", key)
		// The copy is in the backup: the snapshot need not take space twice.
		kind, id, _ := strings.Cut(key, "/")
		if kind == model.KindDBSnapshot {
			_, err = c.rds.DeleteDBSnapshot(ctx, &sdkrds.DeleteDBSnapshotInput{DBSnapshotIdentifier: &id})
		} else {
			_, err = c.rds.DeleteDBClusterSnapshot(ctx, &sdkrds.DeleteDBClusterSnapshotInput{DBClusterSnapshotIdentifier: &id})
		}
		if err != nil {
			return err
		}
	}

	// Buckets: every object.
	buckets, err := c.s3.ListBuckets(ctx, &sdks3.ListBucketsInput{})
	if err != nil {
		return err
	}
	for _, b := range buckets.Buckets {
		bucketDir := filepath.Join(dir, "s3", *b.Name)
		saved, size, err := c.downloadBucket(ctx, *b.Name, bucketDir)
		if err != nil {
			return err
		}
		if again {
			if err := prune(bucketDir, saved); err != nil {
				return err
			}
		}
		m.Buckets = append(m.Buckets, *b.Name)
		fmt.Printf("bucket %s: %d objects, %s\n", *b.Name, len(saved), model.FormatBytes(size))
	}
	out, _ := json.MarshalIndent(m, "", "  ")
	if err := os.WriteFile(filepath.Join(dir, "manifest.json"), out, 0o600); err != nil {
		return err
	}
	fmt.Println("backup written to", dir)
	return nil
}

// downloadSnapshot waits for a snapshot and saves its spec and dump.
func (c *clients) downloadSnapshot(ctx context.Context, key, dir string) error {
	deadline := time.Now().Add(30 * time.Minute)
	for {
		req, err := http.NewRequest(http.MethodGet, c.api+"/_cotton/snapshots/"+key+"/dump", nil)
		if err != nil {
			return err
		}
		if err := authorize(c.cfg, req); err != nil {
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			return err
		}
		if resp.StatusCode == http.StatusOK {
			defer resp.Body.Close()
			if err := os.MkdirAll(filepath.Join(dir, filepath.Dir(key)), 0o700); err != nil {
				return err
			}
			if err := os.WriteFile(filepath.Join(dir, key+".json"), []byte(resp.Header.Get("X-Cotton-Snapshot")), 0o600); err != nil {
				return err
			}
			f, err := os.OpenFile(filepath.Join(dir, key+".dump"), os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = io.Copy(f, resp.Body)
			return err
		}
		resp.Body.Close()
		if time.Now().After(deadline) {
			return fmt.Errorf("snapshot %s not available after 30 minutes", key)
		}
		time.Sleep(2 * time.Second)
	}
}

// prune removes the files under dir that are not in saved: objects an
// earlier backup to the same folder had, deleted since. A restore would
// bring them back.
func prune(dir string, saved map[string]bool) error {
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || saved[path] {
			return err
		}
		return os.Remove(path)
	})
	if os.IsNotExist(err) {
		return nil // an empty bucket
	}
	return err
}

// downloadBucket saves every object of a bucket under dir, and returns the
// files it wrote and their total size.
func (c *clients) downloadBucket(ctx context.Context, bucket, dir string) (map[string]bool, int64, error) {
	saved, total := map[string]bool{}, int64(0)
	p := sdks3.NewListObjectsV2Paginator(c.s3, &sdks3.ListObjectsV2Input{Bucket: &bucket})
	for p.HasMorePages() {
		page, err := p.NextPage(ctx)
		if err != nil {
			return saved, total, err
		}
		for _, o := range page.Contents {
			key := *o.Key
			if strings.HasSuffix(key, "/") {
				continue
			}
			path := filepath.Join(dir, filepath.FromSlash(key))
			if !strings.HasPrefix(path, filepath.Clean(dir)+string(filepath.Separator)) {
				return saved, total, fmt.Errorf("object key %q leaves the bucket's folder", key)
			}
			obj, err := c.s3.GetObject(ctx, &sdks3.GetObjectInput{Bucket: &bucket, Key: &key})
			if err != nil {
				return saved, total, err
			}
			if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
				obj.Body.Close()
				return saved, total, err
			}
			f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
			if err == nil {
				var w int64
				w, err = io.Copy(f, obj.Body)
				total += w
				f.Close()
			}
			obj.Body.Close()
			if err != nil {
				return saved, total, err
			}
			saved[path] = true
		}
	}
	return saved, total, nil
}

func restore(args []string) error {
	dir, rest, err := splitDir("restore", args)
	if err != nil {
		return err
	}
	cfg, err := app.ParseFlags("restore", rest)
	if err != nil {
		return err
	}
	b, err := os.ReadFile(filepath.Join(dir, "manifest.json"))
	if err != nil {
		return fmt.Errorf("not a cotton backup: %w", err)
	}
	var m manifest
	if err := json.Unmarshal(b, &m); err != nil {
		return err
	}
	c, err := connect(cfg)
	if err != nil {
		return err
	}
	ctx := context.Background()
	for _, bucket := range m.Buckets {
		if _, err := c.s3.HeadBucket(ctx, &sdks3.HeadBucketInput{Bucket: &bucket}); err != nil {
			if _, err := c.s3.CreateBucket(ctx, &sdks3.CreateBucketInput{Bucket: &bucket}); err != nil {
				return fmt.Errorf("create bucket %s: %w", bucket, err)
			}
		}
		root := filepath.Join(dir, "s3", bucket)
		n := 0
		err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, _ := filepath.Rel(root, path)
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			key := filepath.ToSlash(rel)
			_, err = c.s3.PutObject(ctx, &sdks3.PutObjectInput{Bucket: &bucket, Key: &key, Body: f})
			n++
			return err
		})
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		fmt.Printf("bucket %s: %d objects\n", bucket, n)
	}
	for _, key := range m.Snapshots {
		spec, err := os.ReadFile(filepath.Join(dir, "databases", key+".json"))
		if err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(dir, "databases", key+".dump"))
		if err != nil {
			return err
		}
		req, _ := http.NewRequest(http.MethodPut, c.api+"/_cotton/snapshots/"+key, f)
		req.Header.Set("X-Cotton-Snapshot", string(spec))
		if err := authorize(c.cfg, req); err != nil {
			f.Close()
			return err
		}
		resp, err := http.DefaultClient.Do(req)
		f.Close()
		if err != nil {
			return err
		}
		body, _ := io.ReadAll(resp.Body)
		resp.Body.Close()
		switch resp.StatusCode {
		case http.StatusCreated:
			fmt.Println("snapshot", key, "imported")
		case http.StatusConflict:
			fmt.Println("snapshot", key, "already there")
		default:
			return fmt.Errorf("import %s: %s %s", key, resp.Status, body)
		}
	}
	fmt.Println("restore a database from its snapshot with snapshot_identifier in Tofu, or:")
	fmt.Println("  aws rds restore-db-instance-from-db-snapshot --db-instance-identifier NEW --db-snapshot-identifier ID")
	fmt.Println("  aws docdb restore-db-cluster-from-snapshot --db-cluster-identifier NEW --snapshot-identifier ID --engine docdb")
	return nil
}
