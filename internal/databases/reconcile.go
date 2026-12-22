package databases

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/jlvoiseux/cotton-cloud/internal/environments"
	"github.com/jlvoiseux/cotton-cloud/internal/model"
	"github.com/jlvoiseux/cotton-cloud/internal/reconcile"
	"github.com/jlvoiseux/cotton-cloud/internal/runtime"
	"github.com/jlvoiseux/cotton-cloud/internal/store"
)

// Desired is a database container: which VPC, which service's hostnames
// (rds, docdb, cache) and which engine.
type Desired struct {
	VPCID   string
	Service string
	Engine  Engine
	// Exporter, if set, runs next to the database once it is available.
	Exporter *Exporter
	// Size caps the container (zero: no cap).
	Size model.Resources
	// Backup dumps and restores the engine; Restore, if set, is loaded
	// once the database is up.
	Backup  Backup
	Restore *Restore
	// Password is the master password, which the database is set to once
	// up; it may hold one of PasswordHistory (newest last) until then.
	Password        string
	PasswordHistory []string
	// FinalSnapshot (of FinalSnapshotKind) is taken before the container
	// is removed.
	FinalSnapshotKind, FinalSnapshot string
}

// Reconciler runs one kind of database. Desired reads an object's spec;
// with an error it still names the container (Service) if it can, so a
// database that cannot run can be deleted.
type Reconciler struct {
	Instance string
	Store    *store.Store
	Docker   runtime.Docker
	Desired  func(o *store.Object) (Desired, error)
}

var _ reconcile.Reconciler = (*Reconciler)(nil)

func (r *Reconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	d, err := r.Desired(o)
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if environments.Stopped(r.Store, o.Tags) {
		// Stopped with its data: the volume stays, the status too. One not
		// created yet is created first, so the API has an address to
		// report; the next pass stops it.
		name := model.DBContainerName(r.Instance, d.Service, o.ID)
		c, err := r.Docker.InspectContainer(ctx, name)
		if err != nil {
			return reconcile.Outcome{}, err
		}
		if c != nil {
			for _, c := range []string{name + "-exporter", name} {
				if err := r.Docker.StopContainer(ctx, c); err != nil {
					return reconcile.Outcome{}, err
				}
			}
			return reconcile.Outcome{Phase: store.PhaseStopped}, nil
		}
	}
	vpc, err := r.Store.Get(model.KindVPC, d.VPCID)
	if err != nil {
		return reconcile.Outcome{}, fmt.Errorf("VPC %s: %w", d.VPCID, err)
	}
	if vpc.Phase != store.PhaseActive {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	name := model.DBContainerName(r.Instance, d.Service, o.ID)
	address := model.DBAddress(o.ID, d.Service)
	// The port on the Mac is picked once and kept: connection strings
	// survive container and Docker restarts.
	var prev model.DBStatus
	o.DecodeStatus(&prev)
	if d.Restore != nil && prev.Restored != d.Restore.ID && prev.RestoreStarted == d.Restore.ID {
		// A load was interrupted, or failed: the data may hold part of the
		// dump. Start over from an empty volume.
		if err := r.Docker.RemoveContainer(ctx, name); err != nil {
			return reconcile.Outcome{}, err
		}
		if err := r.Docker.RemoveVolume(ctx, volume(name)); err != nil {
			return reconcile.Outcome{}, err
		}
		prev.RestoreStarted, prev.PasswordHash = "", ""
	}
	hostPort := prev.HostPort
	if hostPort == 0 {
		if hostPort, err = runtime.FreePort(); err != nil {
			return reconcile.Outcome{}, err
		}
	}
	c, err := r.Docker.EnsureContainer(ctx, runtime.ContainerSpec{
		Name:    name,
		Image:   d.Engine.Image,
		Cmd:     d.Engine.Cmd,
		Env:     d.Engine.Env,
		Labels:  runtime.ManagedLabels(r.Instance, o.Kind, o.ID),
		Network: model.VPCNetworkName(r.Instance, d.VPCID),
		Aliases: []string{address},
		Ports:   []runtime.Port{{HostPort: hostPort, ContainerPort: d.Engine.Port}},
		Mounts:  []string{volume(name) + ":" + d.Engine.DataPath},
		Memory:  d.Size.MemoryBytes,
		CPUs:    d.Size.VCPUs,
	})
	if err != nil {
		return reconcile.Outcome{}, err
	}
	status := model.DBStatus{Container: name, Address: address, Port: d.Engine.Port, HostPort: c.HostPort(d.Engine.Port, "tcp"),
		MemoryBytes: d.Size.MemoryBytes, Restored: prev.Restored, RestoreStarted: prev.RestoreStarted}
	code, out, err := r.Docker.Exec(ctx, name, d.Engine.Ready)
	if err != nil || code != 0 || !strings.Contains(out, d.Engine.ReadyOutput) {
		return reconcile.Outcome{Phase: store.PhasePending, Status: status, RequeueAfter: 2 * time.Second}, nil
	}
	if err := r.syncPassword(ctx, name, d, &status, prev.PasswordHash); err != nil {
		return reconcile.Outcome{Phase: store.PhasePending, Status: status}, err
	}
	if d.Restore != nil && status.Restored != d.Restore.ID {
		if d.Restore.Err != nil {
			return reconcile.Outcome{Phase: store.PhasePending, Status: status}, fmt.Errorf("restore %s: %w", d.Restore.ID, d.Restore.Err)
		}
		if d.Restore.File == "" {
			// The snapshot is not taken yet.
			return reconcile.Outcome{Phase: store.PhasePending, Status: status, RequeueAfter: reconcile.DefaultPoll}, nil
		}
		// Recorded first: a load cut short is started over (see above).
		status.RestoreStarted = d.Restore.ID
		if err := r.Store.UpdateStatus(o.Kind, o.ID, store.StatusUpdate{Phase: store.PhasePending, Status: status}); err != nil {
			return reconcile.Outcome{}, err
		}
		if err := LoadDump(ctx, r.Docker, name, d.Backup, d.Restore.File); err != nil {
			return reconcile.Outcome{Status: status}, fmt.Errorf("restore %s: %w", d.Restore.ID, err)
		}
		if d.Restore.Password != "" {
			d.PasswordHistory = append(slices.Clone(d.PasswordHistory), d.Restore.Password)
		}
		if err := r.syncPassword(ctx, name, d, &status, ""); err != nil {
			return reconcile.Outcome{Status: status}, err
		}
		status.Restored, status.RestoreStarted = d.Restore.ID, ""
	}
	if e := d.Exporter; e != nil {
		exporter := exporterAlias(address)
		if _, err := r.Docker.EnsureContainer(ctx, runtime.ContainerSpec{
			Name:    name + "-exporter",
			Image:   e.Image,
			Cmd:     e.Cmd,
			Env:     e.Env,
			Labels:  runtime.ManagedLabels(r.Instance, o.Kind, o.ID),
			Network: model.VPCNetworkName(r.Instance, d.VPCID),
			Aliases: []string{exporter},
			Memory:  128 * model.MiB,
		}); err != nil {
			return reconcile.Outcome{}, fmt.Errorf("exporter: %w", err)
		}
		status.Exporter = fmt.Sprintf("%s:%d", exporter, e.Port)
	}
	return reconcile.Outcome{Status: status}, nil
}

// exporterAlias is the exporter's hostname on the VPC network.
func exporterAlias(address string) string { return "exporter." + address }

// Finalize removes the container and its data, as deleting a database
// without a final snapshot does.
func (r *Reconciler) Finalize(ctx context.Context, o *store.Object) error {
	d, err := r.Desired(o)
	if d.Service == "" {
		return err
	}
	if wait, err := waitForFinal(r.Store, d.FinalSnapshotKind, d.FinalSnapshot); err != nil || wait {
		if err == nil {
			err = fmt.Errorf("waiting for the final snapshot %s", d.FinalSnapshot)
		}
		return err
	}
	name := model.DBContainerName(r.Instance, d.Service, o.ID)
	if err := r.Docker.RemoveContainer(ctx, name+"-exporter"); err != nil {
		return err
	}
	if err := r.Docker.RemoveContainer(ctx, name); err != nil {
		return err
	}
	return r.Docker.RemoveVolume(ctx, volume(name))
}

func volume(container string) string { return container + "-data" }

// MemberReconciler follows a parent database: DocumentDB instances are
// available when their cluster is, and share its endpoint.
type MemberReconciler struct {
	Store      *store.Store
	ParentKind string
	// Parent names an object's parent.
	Parent func(o *store.Object) string
}

func (r *MemberReconciler) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	parent, err := r.Store.Get(r.ParentKind, r.Parent(o))
	if err != nil {
		return reconcile.Outcome{}, err
	}
	if parent.Phase == store.PhaseStopped {
		return reconcile.Outcome{Phase: store.PhaseStopped}, nil
	}
	if parent.Phase != store.PhaseActive {
		return reconcile.Outcome{Phase: store.PhasePending, RequeueAfter: reconcile.DefaultPoll}, nil
	}
	var status model.DBStatus
	parent.DecodeStatus(&status)
	return reconcile.Outcome{Status: status}, nil
}

func (r *MemberReconciler) Finalize(ctx context.Context, o *store.Object) error { return nil }

// Choose sends each object to one of several reconcilers, for a kind
// whose objects are realized in different ways (RDS instances: Postgres
// containers, DocumentDB members).
type Choose struct {
	Pick func(o *store.Object) reconcile.Reconciler
}

func (c Choose) Reconcile(ctx context.Context, o *store.Object) (reconcile.Outcome, error) {
	return c.Pick(o).Reconcile(ctx, o)
}

func (c Choose) Finalize(ctx context.Context, o *store.Object) error {
	return c.Pick(o).Finalize(ctx, o)
}

func passwordHash(p string) string {
	sum := sha256.Sum256([]byte(p))
	return hex.EncodeToString(sum[:])
}

// syncPassword sets the database's master password to d.Password, once
// per change (ModifyDBInstance and ModifyDBCluster change it, and a
// container initialized with another password keeps that one).
func (r *Reconciler) syncPassword(ctx context.Context, name string, d Desired, status *model.DBStatus, applied string) error {
	want := passwordHash(d.Password)
	status.PasswordHash = applied
	if d.Engine.SetPassword == nil || d.Password == "" || applied == want {
		return nil
	}
	// The newest password first: the container may already hold it.
	candidates := []string{d.Password}
	for i := len(d.PasswordHistory) - 1; i >= 0; i-- {
		candidates = append(candidates, d.PasswordHistory[i])
	}
	var last string
	for _, old := range candidates {
		code, out, err := r.Docker.Exec(ctx, name, d.Engine.SetPassword(old))
		if err == nil && code == 0 {
			status.PasswordHash = want
			return nil
		}
		last = strings.TrimSpace(out)
		if err != nil {
			last = err.Error()
		}
	}
	return fmt.Errorf("set the master password: %s", last)
}
