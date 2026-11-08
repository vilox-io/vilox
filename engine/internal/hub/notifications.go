package hub

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

// NotificationConfig is an explicit authorization for one project and its fixed
// webhook destinations. Task payloads never select a destination.
type NotificationConfig struct {
	HubURL         string               `json:"hubUrl"`
	TokenFile      string               `json:"tokenFile"`
	Schema         string               `json:"schema"`
	TeamID         string               `json:"teamId"`
	ProjectID      string               `json:"projectId"`
	PollSeconds    int                  `json:"pollSeconds"`
	TimeoutSeconds int                  `json:"timeoutSeconds"`
	Targets        []NotificationTarget `json:"targets"`
}

type NotificationTarget struct {
	ID          string `json:"targetId"`
	URL         string `json:"url"`
	TokenFile   string `json:"tokenFile,omitempty"`
	BearerToken string `json:"-"`
}

type Notifier struct {
	db     *sql.DB
	lock   *os.File
	client *Client
	config NotificationConfig
	http   *http.Client
}

type NotificationTick struct {
	Delivered int `json:"delivered"`
	Failed    int `json:"failed"`
	Unknown   int `json:"unknown"`
	Acked     int `json:"acked"`
}

func OpenNotifier(cfg NotificationConfig, client *Client, root string) (_ *Notifier, err error) {
	if !filepath.IsAbs(root) || cfg.TeamID == "" || cfg.ProjectID == "" || cfg.PollSeconds < 1 || cfg.TimeoutSeconds < 1 || len(cfg.Targets) == 0 {
		return nil, fmt.Errorf("notification project, targets, positive poll/timeout seconds and absolute state root are required")
	}
	seen := map[string]bool{}
	bindings := []any{client.URL, cfg.TeamID, cfg.ProjectID, digest([]byte(client.Token))}
	for _, target := range cfg.Targets {
		u, parseErr := url.Parse(target.URL)
		if parseErr != nil || u.Host == "" || u.User != nil || u.Fragment != "" || target.ID == "" || seen[target.ID] {
			return nil, fmt.Errorf("notification target IDs must be unique; explicit URLs cannot contain user information or fragments")
		}
		ip := net.ParseIP(u.Hostname())
		if u.Scheme != "https" && (u.Scheme != "http" || ip == nil || !ip.IsLoopback()) {
			return nil, fmt.Errorf("notification target requires HTTPS or literal loopback HTTP")
		}
		seen[target.ID] = true
		bindings = append(bindings, []string{target.ID, target.URL, digest([]byte(target.BearerToken))})
	}
	if err = os.MkdirAll(root, 0700); err != nil {
		return nil, err
	}
	if err = os.Chmod(root, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(root, "notifications.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err = unix.Flock(int(lock.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		lock.Close()
		return nil, fmt.Errorf("notification state is already owned: %w", err)
	}
	uri := url.URL{Scheme: "file", Path: filepath.Join(root, "notifications.sqlite")}
	uri.RawQuery = url.Values{"_pragma": {"journal_mode(WAL)", "synchronous(FULL)", "fullfsync(ON)", "busy_timeout(5000)"}}.Encode()
	db, err := sql.Open("sqlite", uri.String())
	if err != nil {
		lock.Close()
		return nil, err
	}
	db.SetMaxOpenConns(1)
	n := &Notifier{db: db, lock: lock, client: client, config: cfg, http: &http.Client{Timeout: time.Duration(cfg.TimeoutSeconds) * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}}
	defer func() {
		if err != nil {
			n.Close()
		}
	}()
	_, err = db.Exec(`
CREATE TABLE IF NOT EXISTS binding(value TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS authorized_targets(id TEXT PRIMARY KEY,url TEXT NOT NULL,url_sha256 TEXT NOT NULL,credential_sha256 TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS notification_events(id TEXT PRIMARY KEY,body BLOB NOT NULL,ack_request TEXT NOT NULL,ack_state TEXT NOT NULL,ack_error TEXT NOT NULL);
CREATE TABLE IF NOT EXISTS deliveries(event TEXT NOT NULL,target TEXT NOT NULL,id TEXT NOT NULL UNIQUE,state TEXT NOT NULL,PRIMARY KEY(event,target));
CREATE TABLE IF NOT EXISTS attempts(id TEXT PRIMARY KEY,event TEXT NOT NULL,target TEXT NOT NULL,started INTEGER NOT NULL,finished INTEGER,state TEXT NOT NULL,http_status INTEGER NOT NULL,error_kind TEXT NOT NULL);`)
	if err != nil {
		return nil, err
	}
	var mode string
	var synchronous int
	if err = db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		return nil, err
	}
	if err = db.QueryRow("PRAGMA synchronous").Scan(&synchronous); err != nil {
		return nil, err
	}
	if mode != "wal" || synchronous != 2 {
		return nil, fmt.Errorf("notification journal durability is not confirmed")
	}
	var original string
	bound := digest(encode(bindings))
	err = db.QueryRow("SELECT value FROM binding").Scan(&original)
	if err == sql.ErrNoRows {
		_, err = db.Exec("INSERT INTO binding VALUES(?)", bound)
	} else if err == nil && original != bound {
		err = fmt.Errorf("notification source, credentials or targets differ from the retained authorization; use the original configuration")
	}
	if err != nil {
		return nil, err
	}
	for _, target := range cfg.Targets {
		if _, err = db.Exec("INSERT OR IGNORE INTO authorized_targets VALUES(?,?,?,?)", target.ID, target.URL, digest([]byte(target.URL)), digest([]byte(target.BearerToken))); err != nil {
			return nil, err
		}
	}
	// A crash cannot prove whether the receiver committed the HTTP request.
	_, err = db.Exec("UPDATE attempts SET state='unknown',finished=?,error_kind='process_interrupted' WHERE state='sending'", time.Now().UnixMilli())
	if err == nil {
		_, err = db.Exec("UPDATE deliveries SET state='unknown' WHERE state='sending'")
	}
	return n, err
}

func (n *Notifier) Close() error {
	err := n.db.Close()
	lockErr := n.lock.Close()
	if err != nil {
		return err
	}
	return lockErr
}

// Tick retries known HTTP rejections at the configured cadence. An ambiguous
// send is retained until the operator explicitly authorizes retryUnknown.
func (n *Notifier) Tick(ctx context.Context, retryUnknown bool) (NotificationTick, error) {
	var result NotificationTick
	var listed struct {
		Events []Outbox `json:"events"`
	}
	if err := n.call(ctx, "outbox.list", id("notify_list"), map[string]any{}, &listed); err != nil {
		return result, err
	}
	for _, event := range listed.Events {
		if event.Acknowledged {
			continue
		}
		tx, err := n.db.Begin()
		if err != nil {
			return result, err
		}
		_, err = tx.Exec("INSERT OR IGNORE INTO notification_events VALUES(?,?,?,'pending','')", event.ID, encode(event), id("notify_ack"))
		for _, target := range n.config.Targets {
			if err != nil {
				break
			}
			_, err = tx.Exec("INSERT OR IGNORE INTO deliveries VALUES(?,?,?,'pending')", event.ID, target.ID, id("delivery"))
		}
		if err != nil {
			tx.Rollback()
			return result, err
		}
		if err = tx.Commit(); err != nil {
			return result, err
		}
	}
	rows, err := n.db.Query("SELECT id,body,ack_request,ack_state FROM notification_events WHERE ack_state!='acked' ORDER BY id")
	if err != nil {
		return result, err
	}
	type pending struct {
		id         string
		body       []byte
		ack, state string
	}
	var events []pending
	for rows.Next() {
		var e pending
		if err = rows.Scan(&e.id, &e.body, &e.ack, &e.state); err != nil {
			rows.Close()
			return result, err
		}
		events = append(events, e)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return result, err
	}
	for _, e := range events {
		allDelivered := true
		for _, target := range n.config.Targets {
			var delivery, state string
			if err = n.db.QueryRow("SELECT id,state FROM deliveries WHERE event=? AND target=?", e.id, target.ID).Scan(&delivery, &state); err != nil {
				return result, err
			}
			if state == "delivered" {
				continue
			}
			if state == "unknown" && !retryUnknown {
				result.Unknown++
				allDelivered = false
				continue
			}
			state, err = n.send(ctx, e.id, e.body, target, delivery)
			if err != nil {
				return result, err
			}
			switch state {
			case "delivered":
				result.Delivered++
			case "failed":
				result.Failed++
				allDelivered = false
			case "unknown":
				result.Unknown++
				allDelivered = false
			}
		}
		if !allDelivered {
			continue
		}
		if err = n.ack(ctx, e.id, e.ack, e.state); err != nil {
			return result, err
		}
		result.Acked++
	}
	return result, nil
}

func (n *Notifier) call(ctx context.Context, method, request string, params any, out any) error {
	return n.client.Call(ctx, Request{RequestID: request, Method: method, TeamID: n.config.TeamID, ProjectID: n.config.ProjectID, Params: encode(params)}, out)
}

func (n *Notifier) send(ctx context.Context, event string, body []byte, target NotificationTarget, delivery string) (string, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, target.URL, bytes.NewReader(encode(map[string]any{"protocol": "vilox-notification/1", "deliveryId": delivery, "targetId": target.ID, "teamId": n.config.TeamID, "projectId": n.config.ProjectID, "event": json.RawMessage(body)})))
	if err != nil {
		return "", err
	}
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("Idempotency-Key", delivery)
	// The Go transport treats Idempotency-Key as replayable when GetBody is
	// available. Only an explicit later attempt may repeat this notification.
	request.GetBody = nil
	request.Close = true
	if target.BearerToken != "" {
		request.Header.Set("Authorization", "Bearer "+target.BearerToken)
	}
	attempt := id("notify_attempt")
	tx, err := n.db.Begin()
	if err != nil {
		return "", err
	}
	_, err = tx.Exec("INSERT INTO attempts VALUES(?,?,?,?,NULL,'sending',0,'')", attempt, event, target.ID, time.Now().UnixMilli())
	if err == nil {
		_, err = tx.Exec("UPDATE deliveries SET state='sending' WHERE event=? AND target=?", event, target.ID)
	}
	if err != nil {
		tx.Rollback()
		return "", err
	}
	if err = tx.Commit(); err != nil {
		return "", err
	}
	response, sendErr := n.http.Do(request)
	state, kind, status := "unknown", "transport_unconfirmed", 0
	if sendErr == nil {
		status = response.StatusCode
		response.Body.Close()
		if status >= 200 && status < 300 {
			state, kind = "delivered", ""
		} else {
			state, kind = "failed", "http_rejected"
		}
	}
	tx, err = n.db.Begin()
	if err != nil {
		return "", err
	}
	_, err = tx.Exec("UPDATE attempts SET state=?,finished=?,http_status=?,error_kind=? WHERE id=?", state, time.Now().UnixMilli(), status, kind, attempt)
	if err == nil {
		_, err = tx.Exec("UPDATE deliveries SET state=? WHERE event=? AND target=?", state, event, target.ID)
	}
	if err != nil {
		tx.Rollback()
		return "", err
	}
	return state, tx.Commit()
}

func (n *Notifier) ack(ctx context.Context, event, request, state string) error {
	confirmed := false
	if state == "sending" {
		var recovered struct {
			Response *Response `json:"response"`
		}
		if err := n.call(ctx, "requests.get", id("notify_ack_read"), map[string]any{"requestId": request}, &recovered); err != nil {
			return err
		}
		if recovered.Response != nil {
			if recovered.Response.Error != nil {
				return recovered.Response.Error
			}
			var result struct {
				Acknowledged bool `json:"acknowledged"`
			}
			if err := json.Unmarshal(recovered.Response.Result, &result); err != nil {
				return err
			}
			confirmed = result.Acknowledged
			if !confirmed {
				return fmt.Errorf("original outbox acknowledgement receipt was not successful")
			}
		}
	}
	if !confirmed {
		if _, err := n.db.Exec("UPDATE notification_events SET ack_state='sending' WHERE id=?", event); err != nil {
			return err
		}
		var result struct {
			Acknowledged bool `json:"acknowledged"`
		}
		if err := n.call(ctx, "outbox.ack", request, map[string]any{"eventId": event}, &result); err != nil {
			_, persistErr := n.db.Exec("UPDATE notification_events SET ack_error='receipt_unconfirmed' WHERE id=?", event)
			if persistErr != nil {
				return persistErr
			}
			return err
		}
		if !result.Acknowledged {
			return fmt.Errorf("outbox acknowledgement was not confirmed")
		}
	}
	_, err := n.db.Exec("UPDATE notification_events SET ack_state='acked',ack_error='' WHERE id=?", event)
	return err
}

// Status emits retained attempts and acknowledgements, never credentials or task
// payloads. It does not poll the Hub, send notifications or retry acknowledgements.
func (n *Notifier) Status(out io.Writer) error {
	result := map[string]any{}
	for name, query := range map[string]string{
		"targets":    "SELECT id,url_sha256 FROM authorized_targets ORDER BY id",
		"events":     "SELECT id,ack_state,ack_error FROM notification_events ORDER BY id",
		"deliveries": "SELECT event,target,id,state FROM deliveries ORDER BY event,target",
		"attempts":   "SELECT id,event,target,started,finished,state,http_status,error_kind FROM attempts ORDER BY started,id",
	} {
		rows, err := n.db.Query(query)
		if err != nil {
			return err
		}
		columns, err := rows.Columns()
		if err != nil {
			rows.Close()
			return err
		}
		items := []map[string]any{}
		for rows.Next() {
			values := make([]any, len(columns))
			refs := make([]any, len(columns))
			for i := range values {
				refs[i] = &values[i]
			}
			if err = rows.Scan(refs...); err != nil {
				rows.Close()
				return err
			}
			item := map[string]any{}
			for i, key := range columns {
				item[key] = values[i]
			}
			items = append(items, item)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return err
		}
		result[name] = items
	}
	return json.NewEncoder(out).Encode(result)
}
