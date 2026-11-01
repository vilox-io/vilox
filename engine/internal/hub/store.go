package hub

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
	_ "modernc.org/sqlite"
)

type Hub struct {
	db      *sql.DB
	config  Config
	now     clock
	lock    *os.File
	schemas *validator
}

func id(prefix string) string {
	var b [16]byte
	if _, err := rand.Read(b[:]); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(b[:])
}
func digest(b []byte) string { x := sha256.Sum256(b); return hex.EncodeToString(x[:]) }
func encode(x any) []byte {
	b, err := json.Marshal(x)
	if err != nil {
		panic(err)
	}
	return b
}

func Open(config Config) (*Hub, error) {
	if config.Root == "" || !filepath.IsAbs(config.Root) || config.OwnerID == "" || len(config.OwnerToken) < 32 || config.Schema == "" || config.LeaseSeconds < 1 || config.HeartbeatSeconds < 1 || config.MaxArtifactBytes < 1 {
		return nil, fail("HUB_CONFIG_REQUIRED")
	}
	schemas, err := loadValidator(config.Schema)
	if err != nil {
		return nil, err
	}
	if err = os.MkdirAll(config.Root, 0700); err != nil {
		return nil, err
	}
	if err = os.Chmod(config.Root, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(config.Root, "hub.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, fail("HUB_STATE_ALREADY_OWNED")
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(config.Root, "hub.sqlite")}
	q := url.Values{"_pragma": {"journal_mode(WAL)", "synchronous(FULL)", "fullfsync(ON)", "foreign_keys(ON)", "busy_timeout(5000)"}}
	uri.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	h := &Hub{db: db, config: config, now: time.Now, lock: lock, schemas: schemas}
	if _, err = db.Exec(`
CREATE TABLE IF NOT EXISTS principals(id TEXT PRIMARY KEY,token_hash TEXT NOT NULL UNIQUE,kind TEXT NOT NULL,team TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS teams(id TEXT PRIMARY KEY,name TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS members(team TEXT NOT NULL,principal TEXT NOT NULL,body BLOB NOT NULL,PRIMARY KEY(team,principal));
CREATE TABLE IF NOT EXISTS projects(id TEXT PRIMARY KEY,team TEXT NOT NULL,name TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS agents(id TEXT PRIMARY KEY,team TEXT NOT NULL,name TEXT NOT NULL,projects BLOB NOT NULL,last_seen INTEGER NOT NULL);
CREATE TABLE IF NOT EXISTS devices(hardware TEXT PRIMARY KEY,team TEXT NOT NULL,agent TEXT NOT NULL,body BLOB NOT NULL,last_seen INTEGER NOT NULL,busy_lease TEXT NOT NULL DEFAULT '');
CREATE TABLE IF NOT EXISTS deployments(agent TEXT NOT NULL,project TEXT NOT NULL,version TEXT NOT NULL,workspace TEXT NOT NULL,definition TEXT NOT NULL,PRIMARY KEY(agent,project,version));
CREATE TABLE IF NOT EXISTS tasks(id TEXT PRIMARY KEY,team TEXT NOT NULL,project TEXT NOT NULL,state TEXT NOT NULL,priority INTEGER NOT NULL,created INTEGER NOT NULL,body BLOB NOT NULL);
CREATE INDEX IF NOT EXISTS tasks_queue ON tasks(team,state,priority DESC,created,id);
CREATE TABLE IF NOT EXISTS requests(principal TEXT NOT NULL,id TEXT NOT NULL,method TEXT NOT NULL,hash TEXT NOT NULL,team TEXT NOT NULL,project TEXT NOT NULL,response BLOB NOT NULL,PRIMARY KEY(principal,id));
CREATE TABLE IF NOT EXISTS artifacts(id TEXT PRIMARY KEY,team TEXT NOT NULL,project TEXT NOT NULL,body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS versions(id TEXT PRIMARY KEY,team TEXT NOT NULL,project TEXT NOT NULL,body BLOB NOT NULL);
CREATE TABLE IF NOT EXISTS outbox(id TEXT PRIMARY KEY,team TEXT NOT NULL,project TEXT NOT NULL,body BLOB NOT NULL);
`); err != nil {
		h.Close()
		return nil, err
	}
	var mode string
	var syncMode int
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil || mode != "wal" {
		h.Close()
		return nil, fail("HUB_DURABILITY_UNCONFIRMED")
	}
	if err = db.QueryRow("PRAGMA synchronous").Scan(&syncMode); err != nil || syncMode != 2 {
		h.Close()
		return nil, fail("HUB_DURABILITY_UNCONFIRMED")
	}
	tx, err := db.Begin()
	if err == nil {
		var count int
		err = tx.QueryRow("SELECT count(*) FROM principals").Scan(&count)
		if err == nil && count == 0 {
			_, err = tx.Exec("INSERT INTO principals VALUES(?,?,?,?)", config.OwnerID, digest([]byte(config.OwnerToken)), "owner", "")
		}
		if err == nil {
			var kind string
			err = tx.QueryRow("SELECT kind FROM principals WHERE id=? AND token_hash=?", config.OwnerID, digest([]byte(config.OwnerToken))).Scan(&kind)
			if err == nil && kind != "owner" {
				err = fail("HUB_OWNER_MISMATCH")
			}
		}
		if err == nil {
			err = tx.Commit()
		} else {
			tx.Rollback()
		}
	}
	if err != nil {
		h.Close()
		return nil, fmt.Errorf("Hub owner bootstrap: %w", err)
	}
	for _, name := range []string{"hub.sqlite", "hub.sqlite-wal", "hub.sqlite-shm"} {
		if err = os.Chmod(filepath.Join(config.Root, name), 0600); err != nil && !os.IsNotExist(err) {
			h.Close()
			return nil, err
		}
	}
	return h, nil
}
func (h *Hub) Close() error {
	err := h.db.Close()
	if h.lock != nil {
		h.lock.Close()
	}
	return err
}

func (h *Hub) authenticate(ctx context.Context, token string) (principal, error) {
	var p principal
	err := h.db.QueryRowContext(ctx, "SELECT id,kind,team FROM principals WHERE token_hash=?", digest([]byte(token))).Scan(&p.id, &p.kind, &p.team)
	if errors.Is(err, sql.ErrNoRows) {
		return p, fail("HUB_UNAUTHORIZED")
	}
	return p, err
}
func access(tx *sql.Tx, p principal, team, project string, write, admin bool) error {
	if p.kind == "owner" {
		return nil
	}
	if p.kind != "member" {
		return fail("HUB_FORBIDDEN")
	}
	var body []byte
	if err := tx.QueryRow("SELECT body FROM members WHERE team=? AND principal=?", team, p.id).Scan(&body); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return fail("HUB_FORBIDDEN")
		}
		return err
	}
	var m Member
	if err := json.Unmarshal(body, &m); err != nil {
		return err
	}
	if admin && m.Role != "admin" || write && m.Role == "viewer" {
		return fail("HUB_FORBIDDEN")
	}
	if project != "" && m.Role != "admin" && !contains(m.Projects, project) {
		return fail("HUB_FORBIDDEN")
	}
	return nil
}
func contains(xs []string, x string) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}
func agentAccess(tx *sql.Tx, p principal, team, project string) error {
	if p.kind != "agent" || p.team != team {
		return fail("HUB_FORBIDDEN")
	}
	var body []byte
	if err := tx.QueryRow("SELECT projects FROM agents WHERE id=? AND team=?", p.id, team).Scan(&body); err != nil {
		return err
	}
	var projects []string
	if err := json.Unmarshal(body, &projects); err != nil {
		return err
	}
	if project != "" && !contains(projects, project) {
		return fail("HUB_FORBIDDEN")
	}
	return nil
}
func projectExists(tx *sql.Tx, team, project string) error {
	var id string
	err := tx.QueryRow("SELECT id FROM projects WHERE id=? AND team=?", project, team).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return fail("HUB_NOT_FOUND")
	}
	return err
}
func putTask(tx *sql.Tx, t Task) error {
	_, err := tx.Exec("UPDATE tasks SET state=?,body=? WHERE id=?", t.State, encode(t), t.ID)
	return err
}
func getTask(tx *sql.Tx, team, project, id string) (Task, error) {
	var t Task
	var b []byte
	err := tx.QueryRow("SELECT body FROM tasks WHERE id=? AND team=? AND project=?", id, team, project).Scan(&b)
	if errors.Is(err, sql.ErrNoRows) {
		return t, fail("HUB_NOT_FOUND")
	}
	if err != nil {
		return t, err
	}
	err = json.Unmarshal(b, &t)
	return t, err
}
func event(tx *sql.Tx, t Task, kind string, now int64) error {
	e := Outbox{ID: id("event"), ProjectID: t.ProjectID, Kind: kind, TaskID: t.ID, CreatedAt: now, Task: &t}
	_, err := tx.Exec("INSERT INTO outbox VALUES(?,?,?,?)", e.ID, t.TeamID, t.ProjectID, encode(e))
	return err
}
func tasks(tx *sql.Tx, team string) ([]Task, error) {
	rows, err := tx.Query("SELECT body FROM tasks WHERE team=? ORDER BY priority DESC,created,id", team)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	xs := []Task{}
	for rows.Next() {
		var b []byte
		var t Task
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &t); err != nil {
			return nil, err
		}
		xs = append(xs, t)
	}
	return xs, rows.Err()
}
func (h *Hub) expire(tx *sql.Tx, now int64) error {
	rows, err := tx.Query("SELECT body FROM tasks WHERE state IN ('leased','running')")
	if err != nil {
		return err
	}
	var expired []Task
	for rows.Next() {
		var b []byte
		var t Task
		if err = rows.Scan(&b); err != nil {
			rows.Close()
			return err
		}
		if err = json.Unmarshal(b, &t); err != nil {
			rows.Close()
			return err
		}
		if t.Lease != nil && t.Lease.ExpiresAt <= now {
			expired = append(expired, t)
		}
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return err
	}
	for _, t := range expired {
		t.State = "unknown"
		t.Outcome = "unknown"
		if err = putTask(tx, t); err != nil {
			return err
		}
		if err = event(tx, t, "task.lease_expired", now); err != nil {
			return err
		}
	}
	return nil
}
