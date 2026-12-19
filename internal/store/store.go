// Package store keeps Cotton Cloud's infrastructure objects in SQLite.
//
// The AWS facade writes desired state (Spec) and reconcilers write actual
// state (Phase, Status, Message). Everything survives a restart: on boot the
// reconcilers read the store back and converge the runtime to it.
package store

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"

	"github.com/jlvoiseux/cotton-cloud/internal/apierr"
)

// Phases shared by every kind. Services map them to their own status names
// (EKS CREATING/ACTIVE, RDS creating/available, ...).
const (
	PhasePending  = "pending"  // recorded, not converged yet
	PhaseActive   = "active"   // converged
	PhaseFailed   = "failed"   // last reconcile failed, retrying
	PhaseDeleting = "deleting" // delete requested, tearing down
	PhaseStopped  = "stopped"  // its environment is stopped; state is kept
)

// Object is one infrastructure object: a VPC, a cluster, a node group, a
// database, or a plain record such as an IAM role.
type Object struct {
	Kind   string
	ID     string
	Parent string // ID of the owning object (a node group's cluster), or ""

	Spec json.RawMessage // desired state, written by the facade
	Tags map[string]string

	Status             json.RawMessage // actual state, written by reconcilers
	Phase              string
	Message            string // last reconcile error, "" once it succeeds
	Generation         int64  // bumped on every Spec change
	ObservedGeneration int64  // the Generation the last reconcile converged
	Deleting           bool

	CreatedAt time.Time
	UpdatedAt time.Time
}

func (o *Object) Key() Key { return Key{Kind: o.Kind, ID: o.ID} }

// DecodeSpec unmarshals the Spec into v.
func (o *Object) DecodeSpec(v any) error { return decode(o.Spec, v) }

// DecodeStatus unmarshals the Status into v. An empty status leaves v as is.
func (o *Object) DecodeStatus(v any) error { return decode(o.Status, v) }

func decode(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

type Key struct {
	Kind string
	ID   string
}

func (k Key) String() string { return k.Kind + "/" + k.ID }

// Store is safe for concurrent use. SQLite serializes writers; a single
// connection keeps transactions simple.
type Store struct {
	db *sql.DB

	mu        sync.RWMutex
	listeners []func(Key)
	change    chan struct{} // closed on the next change; see Changed
}

// Open opens (or creates) the store at path. Use ":memory:" in tests.
func Open(path string) (*Store, error) {
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(on)"
	if path == ":memory:" {
		dsn = "file::memory:"
	} else if err := ownerOnly(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, fmt.Errorf("migrate store: %w", err)
	}
	return s, nil
}

// ownerOnly creates the database file readable by its owner only (0600),
// or narrows an existing one: it holds passwords and parameters in plain
// text. SQLite gives the WAL and shared-memory files the database's mode.
func ownerOnly(path string) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return err
	}
	f.Close()
	return os.Chmod(path, 0o600)
}

func (s *Store) Close() error { return s.db.Close() }

// migrations are applied in order; PRAGMA user_version records progress.
var migrations = []string{
	`CREATE TABLE objects (
		kind                TEXT    NOT NULL,
		id                  TEXT    NOT NULL,
		parent              TEXT    NOT NULL DEFAULT '',
		spec                TEXT    NOT NULL,
		tags                TEXT    NOT NULL DEFAULT '{}',
		status              TEXT    NOT NULL DEFAULT '',
		phase               TEXT    NOT NULL,
		message             TEXT    NOT NULL DEFAULT '',
		generation          INTEGER NOT NULL,
		observed_generation INTEGER NOT NULL DEFAULT 0,
		deleting            INTEGER NOT NULL DEFAULT 0,
		created_at          TEXT    NOT NULL,
		updated_at          TEXT    NOT NULL,
		PRIMARY KEY (kind, id)
	);
	CREATE INDEX objects_by_parent ON objects (kind, parent);`,
	`CREATE TABLE events (
		seq       INTEGER PRIMARY KEY AUTOINCREMENT,
		time      TEXT    NOT NULL,
		last_time TEXT    NOT NULL,
		kind      TEXT    NOT NULL,
		id        TEXT    NOT NULL,
		type      TEXT    NOT NULL,
		reason    TEXT    NOT NULL,
		message   TEXT    NOT NULL DEFAULT '',
		count     INTEGER NOT NULL DEFAULT 1
	);
	CREATE INDEX events_by_object ON events (kind, id, seq);`,
}

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow(`PRAGMA user_version`).Scan(&version); err != nil {
		return err
	}
	for i := version; i < len(migrations); i++ {
		tx, err := s.db.Begin()
		if err != nil {
			return err
		}
		if _, err := tx.Exec(migrations[i]); err != nil {
			tx.Rollback()
			return fmt.Errorf("migration %d: %w", i+1, err)
		}
		if _, err := tx.Exec(fmt.Sprintf(`PRAGMA user_version = %d`, i+1)); err != nil {
			tx.Rollback()
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
	}
	return nil
}

// Subscribe registers fn to be called after every change to desired state
// (create, spec update, delete request). Reconcilers use it to enqueue work.
// Status updates do not notify, so reconcilers do not wake themselves up.
func (s *Store) Subscribe(fn func(Key)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.listeners = append(s.listeners, fn)
}

func (s *Store) notify(k Key) {
	s.mu.RLock()
	listeners := append([]func(Key){}, s.listeners...)
	s.mu.RUnlock()
	for _, fn := range listeners {
		fn(k)
	}
}

// Create records a new object with its desired state.
func (s *Store) Create(kind, id, parent string, spec any, tags map[string]string) (*Object, error) {
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return nil, err
	}
	tagsJSON, err := marshalTags(tags)
	if err != nil {
		return nil, err
	}
	t := now()
	_, err = s.db.Exec(`INSERT INTO objects (kind, id, parent, spec, tags, phase, generation, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`, kind, id, parent, string(specJSON), tagsJSON, PhasePending, t, t)
	if err != nil {
		if isUniqueViolation(err) {
			return nil, &apierr.AlreadyExistsError{Kind: kind, ID: id}
		}
		return nil, err
	}
	s.Record(kind, id, EventNormal, "Created", "")
	s.notify(Key{kind, id})
	return s.Get(kind, id)
}

const columns = `kind, id, parent, spec, tags, status, phase, message, generation, observed_generation, deleting, created_at, updated_at`

func (s *Store) Get(kind, id string) (*Object, error) {
	row := s.db.QueryRow(`SELECT `+columns+` FROM objects WHERE kind = ? AND id = ?`, kind, id)
	o, err := scan(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, &apierr.NotFoundError{Kind: kind, ID: id}
	}
	return o, err
}

// List returns every object of a kind, oldest first.
func (s *Store) List(kind string) ([]*Object, error) {
	return s.query(`SELECT `+columns+` FROM objects WHERE kind = ? ORDER BY created_at, id`, kind)
}

// ListChildren returns the objects of a kind owned by parent.
func (s *Store) ListChildren(kind, parent string) ([]*Object, error) {
	return s.query(`SELECT `+columns+` FROM objects WHERE kind = ? AND parent = ? ORDER BY created_at, id`, kind, parent)
}

// ListAll returns every object, for resyncs.
func (s *Store) ListAll() ([]*Object, error) {
	return s.query(`SELECT ` + columns + ` FROM objects ORDER BY created_at, id`)
}

func (s *Store) query(q string, args ...any) ([]*Object, error) {
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []*Object
	for rows.Next() {
		o, err := scan(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, o)
	}
	return out, rows.Err()
}

// UpdateSpec replaces the desired state and bumps the generation, so the
// reconciler converges again.
func (s *Store) UpdateSpec(kind, id string, spec any) error {
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	res, err := s.db.Exec(`UPDATE objects SET spec = ?, generation = generation + 1, updated_at = ?
		WHERE kind = ? AND id = ? AND spec != ?`, string(specJSON), now(), kind, id, string(specJSON))
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Either missing or unchanged: tell them apart.
		if _, err := s.Get(kind, id); err != nil {
			return err
		}
		return nil
	}
	s.Record(kind, id, EventNormal, "Updated", "desired state changed")
	s.notify(Key{kind, id})
	return nil
}

// SetTags replaces the tags. Tags are metadata: no reconcile is triggered.
func (s *Store) SetTags(kind, id string, tags map[string]string) error {
	tagsJSON, err := marshalTags(tags)
	if err != nil {
		return err
	}
	if err := s.exec(kind, id, `UPDATE objects SET tags = ?, updated_at = ? WHERE kind = ? AND id = ?`, tagsJSON, now(), kind, id); err != nil {
		return err
	}
	s.changed()
	return nil
}

// StatusUpdate is what a reconciler reports after a pass.
type StatusUpdate struct {
	Phase              string
	Status             any // nil keeps the current status
	Message            string
	ObservedGeneration int64 // 0 keeps the current value
}

// UpdateStatus records a reconciler's report. One that changes nothing
// (a resync of a converged object) writes nothing and wakes no watcher.
func (s *Store) UpdateStatus(kind, id string, u StatusUpdate) error {
	statusJSON := ""
	if u.Status != nil {
		b, err := json.Marshal(u.Status)
		if err != nil {
			return err
		}
		statusJSON = string(b)
	}
	// A delete request wins over a reconcile that was still running when it
	// arrived: the phase stays "deleting".
	res, err := s.db.Exec(`UPDATE objects SET
			phase = CASE WHEN deleting = 1 THEN 'deleting' ELSE ?1 END,
			message = ?2,
			status = CASE WHEN ?3 = '' THEN status ELSE ?3 END,
			observed_generation = CASE WHEN ?4 = 0 THEN observed_generation ELSE ?4 END,
			updated_at = ?5
		WHERE kind = ?6 AND id = ?7 AND NOT (
			phase = CASE WHEN deleting = 1 THEN 'deleting' ELSE ?1 END AND message = ?2
			AND (?3 = '' OR status = ?3) AND (?4 = 0 OR observed_generation = ?4))`,
		u.Phase, u.Message, statusJSON, u.ObservedGeneration, now(), kind, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		// Either missing or unchanged: tell them apart.
		_, err := s.Get(kind, id)
		return err
	}
	s.changed()
	return nil
}

// Refresh reads o again. After MarkDeleting the object may already be
// gone (a reconciler with nothing to tear down finalizes it at once): o is
// then returned as deleting, which is what the delete call reports.
func (s *Store) Refresh(o *Object) *Object {
	if fresh, err := s.Get(o.Kind, o.ID); err == nil {
		return fresh
	}
	gone := *o
	gone.Deleting, gone.Phase = true, PhaseDeleting
	return &gone
}

// MarkDeleting records a delete request. The reconciler tears the object
// down, then calls Remove. Marking twice is harmless.
func (s *Store) MarkDeleting(kind, id string) error {
	if err := s.exec(kind, id, `UPDATE objects SET deleting = 1, phase = ?, updated_at = ? WHERE kind = ? AND id = ?`,
		PhaseDeleting, now(), kind, id); err != nil {
		return err
	}
	s.Record(kind, id, EventNormal, "DeleteRequested", "")
	s.notify(Key{kind, id})
	return nil
}

// Remove deletes the object from the store for good.
func (s *Store) Remove(kind, id string) error {
	if err := s.exec(kind, id, `DELETE FROM objects WHERE kind = ? AND id = ?`, kind, id); err != nil {
		return err
	}
	s.Record(kind, id, EventNormal, "Deleted", "")
	return nil
}

func (s *Store) exec(kind, id, q string, args ...any) error {
	res, err := s.db.Exec(q, args...)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return &apierr.NotFoundError{Kind: kind, ID: id}
	}
	return nil
}

type scanner interface{ Scan(dest ...any) error }

func scan(row scanner) (*Object, error) {
	var (
		o                    Object
		spec, tags, status   string
		deleting             int
		createdAt, updatedAt string
	)
	if err := row.Scan(&o.Kind, &o.ID, &o.Parent, &spec, &tags, &status, &o.Phase, &o.Message,
		&o.Generation, &o.ObservedGeneration, &deleting, &createdAt, &updatedAt); err != nil {
		return nil, err
	}
	o.Spec = json.RawMessage(spec)
	if status != "" {
		o.Status = json.RawMessage(status)
	}
	if err := json.Unmarshal([]byte(tags), &o.Tags); err != nil {
		return nil, fmt.Errorf("tags of %s/%s: %w", o.Kind, o.ID, err)
	}
	o.Deleting = deleting != 0
	o.CreatedAt, _ = time.Parse(time.RFC3339Nano, createdAt)
	o.UpdatedAt, _ = time.Parse(time.RFC3339Nano, updatedAt)
	return &o, nil
}

func marshalTags(tags map[string]string) (string, error) {
	if tags == nil {
		tags = map[string]string{}
	}
	b, err := json.Marshal(tags)
	return string(b), err
}

// timeLayout is fixed-width, unlike RFC3339Nano, which drops trailing
// zeros: stored times sort as text in time order (ORDER BY created_at).
const timeLayout = "2006-01-02T15:04:05.000000000Z07:00"

func now() string { return time.Now().UTC().Format(timeLayout) }

func isUniqueViolation(err error) bool {
	return err != nil && strings.Contains(err.Error(), "UNIQUE constraint failed")
}
