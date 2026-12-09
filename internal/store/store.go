// Package store is the only place that talks to SQLite.
//
// The database is the sole source of truth: no process owns the clock, and a
// running block is just a row (ADR-0002). Every mutation that must preserve an
// invariant runs inside a transaction.
package store

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/google/uuid"
	_ "modernc.org/sqlite"

	"projectdoro/internal/clock"
)

// Kind values.
const (
	KindFocus = "focus"
	KindBreak = "break"
)

// Status values.
const (
	StatusRunning = "running"
	StatusPaused  = "paused"
	StatusEnded   = "ended"
)

var (
	ErrProjectNotFound = errors.New("project not found")
	ErrProjectArchived = errors.New("project is archived")
	ErrProjectExists   = errors.New("project already exists")
	ErrBlockActive     = errors.New("a block is already active")
	ErrNoActiveBlock   = errors.New("no active block")
	ErrBlockNotFound   = errors.New("block not found")
	ErrNotRunning      = errors.New("block is not running")
	ErrNotPaused       = errors.New("block is not paused")
	ErrBootMismatch    = errors.New("machine rebooted while the block was running; end time cannot be measured")
	ErrInvalidDuration = errors.New("invalid duration")
	ErrEmptyName       = errors.New("project name must not be empty")
	ErrNameTooLong     = errors.New("project name must be at most 64 characters")
)

// Project is the thing time is attributed to.
type Project struct {
	ID       string
	Name     string
	Archived bool
}

// Span is one contiguous measured interval.
type Span struct {
	ID        string
	BlockID   string
	StartWall time.Time
	StartMono int64
	BootID    string
	EndWall   *time.Time
	EndMono   *int64
}

// Duration measures the span. An open span is measured against the current
// boot; a span opened before a reboot cannot be measured at all.
func (s Span) Duration(clk clock.Clock) (time.Duration, error) {
	if s.EndMono != nil {
		d := *s.EndMono - s.StartMono
		if d < 0 {
			return 0, ErrInvalidDuration
		}
		return time.Duration(d), nil
	}
	if s.BootID != clk.BootID() {
		return 0, ErrBootMismatch
	}
	d := clk.Mono() - s.StartMono
	if d < 0 {
		return 0, ErrInvalidDuration
	}
	return time.Duration(d), nil
}

// Block is a Focus Block or a Break.
type Block struct {
	ID          string
	ProjectID   string // empty for breaks
	ProjectName string
	Kind        string
	TargetMs    int64
	Status      string
	StartedAt   time.Time
	EndedAt     *time.Time
	TimerUnit   string
	NotifiedAt  *time.Time
}

// IsBreak reports whether the block is a break.
func (b Block) IsBreak() bool { return b.Kind == KindBreak }

// BlockData is a block with its spans, for reporting.
type BlockData struct {
	Block
	Spans []Span
}

// Duration sums the block's spans.
func (d BlockData) Duration(clk clock.Clock) (time.Duration, error) {
	var total time.Duration
	for _, sp := range d.Spans {
		v, err := sp.Duration(clk)
		if err != nil {
			return total, err
		}
		total += v
	}
	return total, nil
}

// Store is a handle on the SQLite file.
type Store struct {
	db *sql.DB
}

const schema = `
CREATE TABLE IF NOT EXISTS projects (
  id          TEXT PRIMARY KEY,
  name        TEXT NOT NULL,
  name_norm   TEXT NOT NULL UNIQUE,
  created_at  INTEGER NOT NULL,
  updated_at  INTEGER NOT NULL,
  archived_at INTEGER,
  deleted_at  INTEGER
);

CREATE TABLE IF NOT EXISTS blocks (
  id          TEXT PRIMARY KEY,
  project_id  TEXT REFERENCES projects(id),
  kind        TEXT NOT NULL CHECK (kind IN ('focus','break')),
  target_ms   INTEGER NOT NULL DEFAULT 0,
  status      TEXT NOT NULL CHECK (status IN ('running','paused','ended')),
  started_at  INTEGER NOT NULL,
  ended_at    INTEGER,
  timer_unit  TEXT,
  notified_at INTEGER,
  updated_at  INTEGER NOT NULL,
  deleted_at  INTEGER,
  CHECK (kind = 'break' OR project_id IS NOT NULL)
);

CREATE TABLE IF NOT EXISTS spans (
  id         TEXT PRIMARY KEY,
  block_id   TEXT NOT NULL REFERENCES blocks(id),
  start_wall INTEGER NOT NULL,
  start_mono INTEGER NOT NULL,
  boot_id    TEXT NOT NULL,
  end_wall   INTEGER,
  end_mono   INTEGER,
  updated_at INTEGER NOT NULL
);

CREATE INDEX IF NOT EXISTS idx_spans_block ON spans(block_id);
CREATE INDEX IF NOT EXISTS idx_blocks_status ON blocks(status) WHERE deleted_at IS NULL;
`

// Open opens (creating if needed) the database at path.
func Open(path string) (*Store, error) {
	if path == "" {
		return nil, errors.New("empty database path")
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, fmt.Errorf("create data directory: %w", err)
	}
	dsn := "file:" + path + "?_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(1)"
	db, err := sql.Open("sqlite", dsn)
	if err != nil {
		return nil, err
	}
	// One writer, one connection: the CLI is short-lived and serial, and this
	// removes an entire class of SQLITE_BUSY races between Polybar and a shell.
	db.SetMaxOpenConns(1)
	s := &Store{db: db}
	if err := s.migrate(); err != nil {
		db.Close()
		return nil, err
	}
	return s, nil
}

// Close releases the database.
func (s *Store) Close() error { return s.db.Close() }

func (s *Store) migrate() error {
	var version int
	if err := s.db.QueryRow("PRAGMA user_version").Scan(&version); err != nil {
		return err
	}
	if version >= 1 {
		return nil
	}
	if _, err := s.db.Exec(schema); err != nil {
		return fmt.Errorf("migrate: %w", err)
	}
	if _, err := s.db.Exec("PRAGMA user_version = 1"); err != nil {
		return err
	}
	return nil
}

func (s *Store) tx(fn func(*sql.Tx) error) error {
	t, err := s.db.Begin()
	if err != nil {
		return err
	}
	if err := fn(t); err != nil {
		t.Rollback()
		return err
	}
	return t.Commit()
}

func newID() (string, error) {
	id, err := uuid.NewV7()
	if err != nil {
		return "", err
	}
	return id.String(), nil
}

func norm(name string) string {
	return strings.ToLower(strings.TrimSpace(name))
}

func validateName(name string) error {
	if strings.TrimSpace(name) == "" {
		return ErrEmptyName
	}
	if len([]rune(strings.TrimSpace(name))) > 64 {
		return ErrNameTooLong
	}
	return nil
}

// EnsureProject returns the project, creating it on first use.
func (s *Store) EnsureProject(name string) (Project, error) {
	if err := validateName(name); err != nil {
		return Project{}, err
	}
	name = strings.TrimSpace(name)
	n := norm(name)

	var p Project
	err := s.tx(func(tx *sql.Tx) error {
		row := tx.QueryRow(`SELECT id, name, archived_at FROM projects WHERE name_norm = ? AND deleted_at IS NULL`, n)
		var archived sql.NullInt64
		switch err := row.Scan(&p.ID, &p.Name, &archived); err {
		case nil:
			p.Archived = archived.Valid
			return nil
		case sql.ErrNoRows:
			id, err := newID()
			if err != nil {
				return err
			}
			now := time.Now().UnixMilli()
			if _, err := tx.Exec(`INSERT INTO projects (id, name, name_norm, created_at, updated_at) VALUES (?,?,?,?,?)`,
				id, name, n, now, now); err != nil {
				return err
			}
			p = Project{ID: id, Name: name}
			return nil
		default:
			return err
		}
	})
	return p, err
}

// ProjectByName looks a project up without creating it.
func (s *Store) ProjectByName(name string) (Project, error) {
	var p Project
	var archived sql.NullInt64
	err := s.db.QueryRow(`SELECT id, name, archived_at FROM projects WHERE name_norm = ? AND deleted_at IS NULL`,
		norm(name)).Scan(&p.ID, &p.Name, &archived)
	if errors.Is(err, sql.ErrNoRows) {
		return Project{}, ErrProjectNotFound
	}
	if err != nil {
		return Project{}, err
	}
	p.Archived = archived.Valid
	return p, nil
}

// Projects lists projects ordered by name.
func (s *Store) Projects(includeArchived bool) ([]Project, error) {
	q := `SELECT id, name, archived_at FROM projects WHERE deleted_at IS NULL`
	if !includeArchived {
		q += ` AND archived_at IS NULL`
	}
	q += ` ORDER BY name_norm`
	rows, err := s.db.Query(q)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Project
	for rows.Next() {
		var p Project
		var archived sql.NullInt64
		if err := rows.Scan(&p.ID, &p.Name, &archived); err != nil {
			return nil, err
		}
		p.Archived = archived.Valid
		out = append(out, p)
	}
	return out, rows.Err()
}

// RenameProject changes the display name, keeping the id.
func (s *Store) RenameProject(oldName, newName string) error {
	if err := validateName(newName); err != nil {
		return err
	}
	newName = strings.TrimSpace(newName)
	old, err := s.ProjectByName(oldName)
	if err != nil {
		return err
	}
	n := norm(newName)
	var otherID string
	err = s.db.QueryRow(`SELECT id FROM projects WHERE name_norm = ? AND deleted_at IS NULL`, n).Scan(&otherID)
	if err == nil && otherID != old.ID {
		return ErrProjectExists
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = s.db.Exec(`UPDATE projects SET name = ?, name_norm = ?, updated_at = ? WHERE id = ?`,
		newName, n, time.Now().UnixMilli(), old.ID)
	return err
}

// SetArchived stops a project accepting new blocks without hiding its history.
func (s *Store) SetArchived(name string, archived bool) error {
	p, err := s.ProjectByName(name)
	if err != nil {
		return err
	}
	var archivedAt any
	if archived {
		archivedAt = time.Now().UnixMilli()
	}
	_, err = s.db.Exec(`UPDATE projects SET archived_at = ?, updated_at = ? WHERE id = ?`,
		archivedAt, time.Now().UnixMilli(), p.ID)
	return err
}

var blockColumns = `b.id, COALESCE(b.project_id,''), COALESCE(p.name,''), b.kind, b.target_ms,
	b.status, b.started_at, b.ended_at, COALESCE(b.timer_unit,''), b.notified_at`

func scanBlock(sc interface{ Scan(...any) error }) (Block, error) {
	var b Block
	var startMs int64
	var ended, notified sql.NullInt64
	err := sc.Scan(&b.ID, &b.ProjectID, &b.ProjectName, &b.Kind, &b.TargetMs,
		&b.Status, &startMs, &ended, &b.TimerUnit, &notified)
	if err != nil {
		return b, err
	}
	b.StartedAt = time.UnixMilli(startMs).UTC()
	if ended.Valid {
		t := time.UnixMilli(ended.Int64).UTC()
		b.EndedAt = &t
	}
	if notified.Valid {
		t := time.UnixMilli(notified.Int64).UTC()
		b.NotifiedAt = &t
	}
	return b, nil
}

// ActiveBlock returns the single running or paused block, if any.
func (s *Store) ActiveBlock() (*Block, error) {
	row := s.db.QueryRow(`SELECT ` + blockColumns + `
		FROM blocks b LEFT JOIN projects p ON p.id = b.project_id
		WHERE b.status IN ('running','paused') AND b.deleted_at IS NULL
		ORDER BY b.started_at DESC LIMIT 1`)
	b, err := scanBlock(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// Block returns one block by id.
func (s *Store) Block(id string) (*Block, error) {
	row := s.db.QueryRow(`SELECT `+blockColumns+`
		FROM blocks b LEFT JOIN projects p ON p.id = b.project_id
		WHERE b.id = ?`, id)
	b, err := scanBlock(row)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrBlockNotFound
	}
	if err != nil {
		return nil, err
	}
	return &b, nil
}

// StartBlock opens a block and its first span.
func (s *Store) StartBlock(kind, projectName string, targetMs int64, clk clock.Clock) (*Block, error) {
	var out Block
	err := s.tx(func(tx *sql.Tx) error {
		var active int
		if err := tx.QueryRow(`SELECT COUNT(*) FROM blocks WHERE status IN ('running','paused') AND deleted_at IS NULL`).Scan(&active); err != nil {
			return err
		}
		if active > 0 {
			return ErrBlockActive
		}

		var projectID any
		var displayName string
		if kind == KindFocus {
			name := strings.TrimSpace(projectName)
			if err := validateName(name); err != nil {
				return err
			}
			id, archived, created, err := ensureProjectTx(tx, name)
			if err != nil {
				return err
			}
			if archived {
				return ErrProjectArchived
			}
			projectID = id
			displayName = created
		}

		blockID, err := newID()
		if err != nil {
			return err
		}
		now := clk.Now()
		nowMs := now.UnixMilli()
		if _, err := tx.Exec(`INSERT INTO blocks
			(id, project_id, kind, target_ms, status, started_at, updated_at)
			VALUES (?,?,?,?,?,?,?)`,
			blockID, projectID, kind, targetMs, StatusRunning, nowMs, nowMs); err != nil {
			return err
		}
		if err := openSpanTx(tx, blockID, now, clk); err != nil {
			return err
		}
		out = Block{
			ID: blockID, Kind: kind, TargetMs: targetMs, Status: StatusRunning,
			StartedAt: now, ProjectName: displayName,
		}
		if projectID != nil {
			out.ProjectID = projectID.(string)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return &out, nil
}

func ensureProjectTx(tx *sql.Tx, name string) (id string, archived bool, display string, err error) {
	n := norm(name)
	var archivedAt sql.NullInt64
	row := tx.QueryRow(`SELECT id, name, archived_at FROM projects WHERE name_norm = ? AND deleted_at IS NULL`, n)
	switch e := row.Scan(&id, &display, &archivedAt); {
	case e == nil:
		return id, archivedAt.Valid, display, nil
	case errors.Is(e, sql.ErrNoRows):
		newIDv, err := newID()
		if err != nil {
			return "", false, "", err
		}
		now := time.Now().UnixMilli()
		if _, err := tx.Exec(`INSERT INTO projects (id, name, name_norm, created_at, updated_at) VALUES (?,?,?,?,?)`,
			newIDv, name, n, now, now); err != nil {
			return "", false, "", err
		}
		return newIDv, false, name, nil
	default:
		return "", false, "", e
	}
}

func openSpanTx(tx *sql.Tx, blockID string, now time.Time, clk clock.Clock) error {
	id, err := newID()
	if err != nil {
		return err
	}
	_, err = tx.Exec(`INSERT INTO spans (id, block_id, start_wall, start_mono, boot_id, updated_at)
		VALUES (?,?,?,?,?,?)`, id, blockID, now.UnixMilli(), clk.Mono(), clk.BootID(), now.UnixMilli())
	return err
}

// Pause closes the open span and marks the block paused.
func (s *Store) Pause(id string, clk clock.Clock) error {
	return s.tx(func(tx *sql.Tx) error {
		status, err := blockStatus(tx, id)
		if err != nil {
			return err
		}
		if status != StatusRunning {
			return ErrNotRunning
		}
		if err := closeSpanTx(tx, id, nil, clk); err != nil {
			return err
		}
		return setStatus(tx, id, StatusPaused, nil)
	})
}

// Resume opens a fresh span and marks the block running.
func (s *Store) Resume(id string, clk clock.Clock) error {
	return s.tx(func(tx *sql.Tx) error {
		status, err := blockStatus(tx, id)
		if err != nil {
			return err
		}
		if status != StatusPaused {
			return ErrNotPaused
		}
		now := clk.Now()
		if err := openSpanTx(tx, id, now, clk); err != nil {
			return err
		}
		return setStatus(tx, id, StatusRunning, nil)
	})
}

// End closes the block. at is required when the machine rebooted mid-block and
// optional otherwise; it is the user's explicit declaration of the end time.
func (s *Store) End(id string, at *time.Time, clk clock.Clock) error {
	return s.tx(func(tx *sql.Tx) error {
		status, err := blockStatus(tx, id)
		if err != nil {
			return err
		}
		if status == StatusRunning {
			if err := closeSpanTx(tx, id, at, clk); err != nil {
				return err
			}
		}
		end := clk.Now()
		if at != nil {
			end = at.UTC()
		}
		return setStatus(tx, id, StatusEnded, &end)
	})
}

// Discard soft-deletes a block. Rows are never physically removed so a future
// syncing device cannot resurrect them.
func (s *Store) Discard(id string) error {
	_, err := s.db.Exec(`UPDATE blocks SET deleted_at = ?, updated_at = ? WHERE id = ? AND deleted_at IS NULL`,
		time.Now().UnixMilli(), time.Now().UnixMilli(), id)
	return err
}

// SetTimerUnit records the systemd unit that will fire this block's target.
func (s *Store) SetTimerUnit(id, unit string) error {
	var v any
	if unit != "" {
		v = unit
	}
	_, err := s.db.Exec(`UPDATE blocks SET timer_unit = ?, updated_at = ? WHERE id = ?`,
		v, time.Now().UnixMilli(), id)
	return err
}

// MarkNotified records that the target notification was delivered.
func (s *Store) MarkNotified(id string, at time.Time) error {
	_, err := s.db.Exec(`UPDATE blocks SET notified_at = ?, updated_at = ? WHERE id = ?`,
		at.UnixMilli(), time.Now().UnixMilli(), id)
	return err
}

func blockStatus(tx *sql.Tx, id string) (string, error) {
	var status string
	err := tx.QueryRow(`SELECT status FROM blocks WHERE id = ? AND deleted_at IS NULL`, id).Scan(&status)
	if errors.Is(err, sql.ErrNoRows) {
		return "", ErrNoActiveBlock
	}
	return status, err
}

func setStatus(tx *sql.Tx, id, status string, ended *time.Time) error {
	var endedMs any
	if ended != nil {
		endedMs = ended.UnixMilli()
	}
	_, err := tx.Exec(`UPDATE blocks SET status = ?, ended_at = COALESCE(?, ended_at), updated_at = ?, timer_unit = NULL WHERE id = ?`,
		status, endedMs, time.Now().UnixMilli(), id)
	return err
}

// closeSpanTx closes the open span. With at == nil it measures against the
// current boot; with at != nil the user declares the interval.
func closeSpanTx(tx *sql.Tx, blockID string, at *time.Time, clk clock.Clock) error {
	var (
		spanID    string
		startWall int64
		startMono int64
		bootID    string
	)
	err := tx.QueryRow(`SELECT id, start_wall, start_mono, boot_id FROM spans
		WHERE block_id = ? AND end_mono IS NULL ORDER BY start_wall DESC LIMIT 1`, blockID).
		Scan(&spanID, &startWall, &startMono, &bootID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}

	var endWall time.Time
	var endMono int64
	switch {
	case at != nil:
		endWall = at.UTC()
		declared := endWall.Sub(time.UnixMilli(startWall))
		if declared < 0 {
			return ErrInvalidDuration
		}
		endMono = startMono + declared.Nanoseconds()
	case bootID != clk.BootID():
		return ErrBootMismatch
	default:
		endWall = clk.Now()
		endMono = clk.Mono()
		if endMono < startMono {
			return ErrInvalidDuration
		}
	}

	_, err = tx.Exec(`UPDATE spans SET end_wall = ?, end_mono = ?, updated_at = ? WHERE id = ?`,
		endWall.UnixMilli(), endMono, time.Now().UnixMilli(), spanID)
	return err
}

// Spans returns a block's spans in order.
func (s *Store) Spans(blockID string) ([]Span, error) {
	rows, err := s.db.Query(`SELECT id, block_id, start_wall, start_mono, boot_id, end_wall, end_mono
		FROM spans WHERE block_id = ? ORDER BY start_wall`, blockID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Span
	for rows.Next() {
		var sp Span
		var startMs int64
		var endWall, endMono sql.NullInt64
		if err := rows.Scan(&sp.ID, &sp.BlockID, &startMs, &sp.StartMono, &sp.BootID, &endWall, &endMono); err != nil {
			return nil, err
		}
		sp.StartWall = time.UnixMilli(startMs).UTC()
		if endWall.Valid {
			t := time.UnixMilli(endWall.Int64).UTC()
			sp.EndWall = &t
		}
		if endMono.Valid {
			v := endMono.Int64
			sp.EndMono = &v
		}
		out = append(out, sp)
	}
	return out, rows.Err()
}

// BlocksSince returns blocks (with spans) that started at or after from.
func (s *Store) BlocksSince(from time.Time) ([]BlockData, error) {
	rows, err := s.db.Query(`SELECT `+blockColumns+`
		FROM blocks b LEFT JOIN projects p ON p.id = b.project_id
		WHERE b.deleted_at IS NULL AND b.started_at >= ?
		ORDER BY b.started_at`, from.UnixMilli())
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []BlockData
	byID := map[string]int{}
	for rows.Next() {
		b, err := scanBlock(rows)
		if err != nil {
			return nil, err
		}
		byID[b.ID] = len(out)
		out = append(out, BlockData{Block: b})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return out, nil
	}
	spans, err := s.spansForBlocks(byID)
	if err != nil {
		return nil, err
	}
	for id, idx := range byID {
		out[idx].Spans = spans[id]
	}
	return out, nil
}

func (s *Store) spansForBlocks(byID map[string]int) (map[string][]Span, error) {
	placeholders := make([]string, 0, len(byID))
	args := make([]any, 0, len(byID))
	for id := range byID {
		placeholders = append(placeholders, "?")
		args = append(args, id)
	}
	q := `SELECT id, block_id, start_wall, start_mono, boot_id, end_wall, end_mono
		FROM spans WHERE block_id IN (` + strings.Join(placeholders, ",") + `) ORDER BY start_wall`
	rows, err := s.db.Query(q, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[string][]Span{}
	for rows.Next() {
		var sp Span
		var startMs int64
		var endWall, endMono sql.NullInt64
		if err := rows.Scan(&sp.ID, &sp.BlockID, &startMs, &sp.StartMono, &sp.BootID, &endWall, &endMono); err != nil {
			return nil, err
		}
		sp.StartWall = time.UnixMilli(startMs).UTC()
		if endWall.Valid {
			t := time.UnixMilli(endWall.Int64).UTC()
			sp.EndWall = &t
		}
		if endMono.Valid {
			v := endMono.Int64
			sp.EndMono = &v
		}
		out[sp.BlockID] = append(out[sp.BlockID], sp)
	}
	return out, rows.Err()
}
