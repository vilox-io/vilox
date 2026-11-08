package hub

import (
	"database/sql"
	"encoding/base64"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"time"

	engineclient "dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/contracts"
)

type params struct {
	Name            string          `json:"name"`
	PrincipalID     string          `json:"principalId"`
	Token           string          `json:"token"`
	Role            string          `json:"role"`
	Projects        []string        `json:"projects"`
	AgentID         string          `json:"agentId"`
	Devices         []Device        `json:"devices"`
	CaseVersionID   string          `json:"caseVersionId"`
	Deployments     []Deployment    `json:"deployments"`
	Priority        int             `json:"priority"`
	Platform        string          `json:"platform"`
	HardwareID      string          `json:"hardwareId"`
	Capabilities    []string        `json:"capabilities"`
	TaskID          string          `json:"taskId"`
	LeaseID         string          `json:"leaseId"`
	EngineRequestID string          `json:"engineRequestId"`
	RunID           string          `json:"runId"`
	Outcome         string          `json:"outcome"`
	Result          json.RawMessage `json:"result"`
	ArtifactID      string          `json:"artifactId"`
	ContentType     string          `json:"contentType"`
	Body            string          `json:"body"`
	Kind            string          `json:"kind"`
	Source          string          `json:"source"`
	VersionID       string          `json:"versionId"`
	EventID         string          `json:"eventId"`
	RequestID       string          `json:"requestId"`
	Day             string          `json:"day"`
}

func ensurePrincipal(tx *sql.Tx, p principal, token string) error {
	var hash, kind, team string
	err := tx.QueryRow("SELECT token_hash,kind,team FROM principals WHERE id=?", p.id).Scan(&hash, &kind, &team)
	if err == nil {
		if hash != digest([]byte(token)) || kind != p.kind || team != p.team {
			return fail("HUB_PRINCIPAL_CONFLICT")
		}
		return nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	_, err = tx.Exec("INSERT INTO principals VALUES(?,?,?,?)", p.id, digest([]byte(token)), p.kind, p.team)
	return err
}
func rowsJSON[T any](tx *sql.Tx, query string, args ...any) ([]T, error) {
	rows, err := tx.Query(query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	xs := []T{}
	for rows.Next() {
		var b []byte
		var x T
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &x); err != nil {
			return nil, err
		}
		xs = append(xs, x)
	}
	return xs, rows.Err()
}

func (h *Hub) dispatch(tx *sql.Tx, actor principal, r Request) (any, error) {
	var p params
	if err := json.Unmarshal(r.Params, &p); err != nil {
		return nil, err
	}
	now := h.now().UnixMilli()
	switch r.Method {
	case "teams.create":
		team := id("team")
		_, err := tx.Exec("INSERT INTO teams VALUES(?,?)", team, p.Name)
		return map[string]any{"teamId": team}, err
	case "members.put":
		for _, project := range p.Projects {
			if err := projectExists(tx, r.TeamID, project); err != nil {
				return nil, err
			}
		}
		if err := ensurePrincipal(tx, principal{id: p.PrincipalID, kind: "member"}, p.Token); err != nil {
			return nil, err
		}
		m := Member{p.PrincipalID, p.Role, p.Projects}
		_, err := tx.Exec("INSERT INTO members VALUES(?,?,?) ON CONFLICT(team,principal) DO UPDATE SET body=excluded.body", r.TeamID, p.PrincipalID, encode(m))
		return m, err
	case "members.remove":
		_, err := tx.Exec("DELETE FROM members WHERE team=? AND principal=?", r.TeamID, p.PrincipalID)
		return map[string]any{"removed": true}, err
	case "members.list":
		xs, err := rowsJSON[Member](tx, "SELECT body FROM members WHERE team=? ORDER BY principal", r.TeamID)
		return map[string]any{"members": xs}, err
	case "projects.create":
		project := id("project")
		_, err := tx.Exec("INSERT INTO projects VALUES(?,?,?)", project, r.TeamID, p.Name)
		return map[string]any{"projectId": project}, err
	case "projects.list":
		rows, err := tx.Query("SELECT id,name FROM projects WHERE team=? ORDER BY id", r.TeamID)
		if err != nil {
			return nil, err
		}
		type project struct {
			ID   string `json:"projectId"`
			Name string `json:"name"`
		}
		xs := []project{}
		for rows.Next() {
			var x project
			if err = rows.Scan(&x.ID, &x.Name); err != nil {
				rows.Close()
				return nil, err
			}
			xs = append(xs, x)
		}
		err = rows.Err()
		rows.Close()
		if err != nil {
			return nil, err
		}
		visible := []project{}
		for _, x := range xs {
			if access(tx, actor, r.TeamID, x.ID, false, false) == nil {
				visible = append(visible, x)
			}
		}
		return map[string]any{"projects": visible}, nil
	case "agents.register":
		for _, project := range p.Projects {
			if err := projectExists(tx, r.TeamID, project); err != nil {
				return nil, err
			}
		}
		if err := ensurePrincipal(tx, principal{p.AgentID, "agent", r.TeamID}, p.Token); err != nil {
			return nil, err
		}
		_, err := tx.Exec("INSERT INTO agents VALUES(?,?,?,?,0) ON CONFLICT(id) DO UPDATE SET name=excluded.name,projects=excluded.projects", p.AgentID, r.TeamID, p.Name, encode(p.Projects))
		return map[string]any{"agentId": p.AgentID}, err
	case "agents.heartbeat":
		seen := map[string]bool{}
		for _, d := range p.Devices {
			if seen[d.HardwareID] {
				return nil, fail("HUB_INVALID_PARAMS")
			}
			seen[d.HardwareID] = true
			var owner string
			err := tx.QueryRow("SELECT agent FROM devices WHERE hardware=?", d.HardwareID).Scan(&owner)
			if err == nil && owner != actor.id {
				return nil, fail("HUB_DEVICE_OWNED")
			}
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return nil, err
			}
		}
		deployed := map[string]bool{}
		for _, d := range p.Deployments {
			key := d.ProjectID + ":" + d.CaseVersionID
			if deployed[key] {
				return nil, fail("HUB_INVALID_PARAMS")
			}
			deployed[key] = true
			if err := agentAccess(tx, actor, r.TeamID, d.ProjectID); err != nil {
				return nil, err
			}
			var body []byte
			err := tx.QueryRow("SELECT body FROM versions WHERE id=? AND team=? AND project=?", d.CaseVersionID, r.TeamID, d.ProjectID).Scan(&body)
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fail("HUB_NOT_FOUND")
			}
			if err != nil {
				return nil, err
			}
			var v Version
			if err = json.Unmarshal(body, &v); err != nil {
				return nil, err
			}
			if v.Kind != "case" {
				return nil, fail("HUB_CASE_VERSION_REQUIRED")
			}
		}
		if _, err := tx.Exec("DELETE FROM deployments WHERE agent=?", actor.id); err != nil {
			return nil, err
		}
		for _, d := range p.Deployments {
			if _, err := tx.Exec("INSERT INTO deployments VALUES(?,?,?,?,?)", actor.id, d.ProjectID, d.CaseVersionID, d.WorkspaceID, d.DefinitionHash); err != nil {
				return nil, err
			}
		}
		if _, err := tx.Exec("UPDATE devices SET last_seen=0 WHERE agent=?", actor.id); err != nil {
			return nil, err
		}
		for _, d := range p.Devices {
			if _, err := tx.Exec("INSERT INTO devices(hardware,team,agent,body,last_seen) VALUES(?,?,?,?,?) ON CONFLICT(hardware) DO UPDATE SET body=excluded.body,last_seen=excluded.last_seen", d.HardwareID, r.TeamID, actor.id, encode(d), now); err != nil {
				return nil, err
			}
		}
		_, err := tx.Exec("UPDATE agents SET last_seen=? WHERE id=?", now, actor.id)
		return map[string]any{"acceptedAt": now}, err
	case "agents.list":
		rows, err := tx.Query("SELECT id,name,last_seen FROM agents WHERE team=? ORDER BY id", r.TeamID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		type agent struct {
			ID       string `json:"agentId"`
			Name     string `json:"name"`
			LastSeen int64  `json:"lastSeen"`
		}
		xs := []agent{}
		for rows.Next() {
			var x agent
			if err = rows.Scan(&x.ID, &x.Name, &x.LastSeen); err != nil {
				return nil, err
			}
			xs = append(xs, x)
		}
		return map[string]any{"agents": xs}, rows.Err()
	case "devices.list":
		rows, err := tx.Query("SELECT d.body,d.agent,d.last_seen,d.busy_lease,a.projects FROM devices d JOIN agents a ON d.agent=a.id AND d.team=a.team WHERE d.team=? ORDER BY d.hardware", r.TeamID)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		xs := []DeviceInventory{}
		for rows.Next() {
			var x DeviceInventory
			var body, projects []byte
			var busy string
			if err = rows.Scan(&body, &x.AgentID, &x.LastSeen, &busy, &projects); err != nil {
				return nil, err
			}
			var assigned []string
			if err = json.Unmarshal(projects, &assigned); err != nil {
				return nil, err
			}
			if !contains(assigned, r.ProjectID) {
				continue
			}
			if err = json.Unmarshal(body, &x.Device); err != nil {
				return nil, err
			}
			x.Fresh = x.LastSeen > 0 && x.LastSeen >= now-int64(h.config.HeartbeatSeconds)*1000
			x.Busy = busy != ""
			xs = append(xs, x)
		}
		return map[string]any{"devices": xs}, rows.Err()
	case "tasks.submit":
		var body []byte
		err := tx.QueryRow("SELECT body FROM versions WHERE id=? AND team=? AND project=?", p.CaseVersionID, r.TeamID, r.ProjectID).Scan(&body)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fail("HUB_NOT_FOUND")
		}
		if err != nil {
			return nil, err
		}
		var version Version
		if err = json.Unmarshal(body, &version); err != nil {
			return nil, err
		}
		if version.Kind != "case" {
			return nil, fail("HUB_CASE_VERSION_REQUIRED")
		}
		t := Task{ID: id("task"), TeamID: r.TeamID, ProjectID: r.ProjectID, CaseVersionID: p.CaseVersionID, Priority: p.Priority, Platform: p.Platform, HardwareID: p.HardwareID, Capabilities: p.Capabilities, State: "queued", CreatedAt: now}
		_, err = tx.Exec("INSERT INTO tasks VALUES(?,?,?,?,?,?,?)", t.ID, t.TeamID, t.ProjectID, t.State, t.Priority, t.CreatedAt, encode(t))
		if err != nil {
			return nil, err
		}
		return t, event(tx, t, "task.queued", now)
	case "tasks.get":
		return getTask(tx, r.TeamID, r.ProjectID, p.TaskID)
	case "tasks.cancel":
		t, err := getTask(tx, r.TeamID, r.ProjectID, p.TaskID)
		if err != nil {
			return nil, err
		}
		if t.State == "finished" || t.CancelRequested {
			return t, nil
		}
		t.CancelRequested = true
		if t.State == "queued" || t.Lease != nil && t.Lease.EngineRequestID == "" {
			t.State = "finished"
			t.Outcome = "cancelled"
			if t.Lease != nil {
				if _, err = tx.Exec("UPDATE devices SET busy_lease='' WHERE hardware=? AND busy_lease=?", t.Lease.HardwareID, t.Lease.ID); err != nil {
					return nil, err
				}
			}
		}
		if err = putTask(tx, t); err != nil {
			return nil, err
		}
		return t, event(tx, t, "task.cancel_requested", now)
	case "tasks.list", "tasks.owned":
		xs, err := tasks(tx, r.TeamID)
		if err != nil {
			return nil, err
		}
		found := []Task{}
		for _, t := range xs {
			if t.ProjectID != r.ProjectID {
				continue
			}
			if r.Method == "tasks.owned" && (t.Lease == nil || t.Lease.AgentID != actor.id || t.State == "finished") {
				continue
			}
			found = append(found, t)
		}
		return map[string]any{"tasks": found}, nil
	case "tasks.claim":
		return h.claim(tx, actor, r.TeamID, r.ProjectID, now)
	case "tasks.dispatch", "tasks.cancelDispatch", "tasks.renew", "tasks.bind", "tasks.complete":
		t, err := getTask(tx, r.TeamID, r.ProjectID, p.TaskID)
		if err != nil {
			return nil, err
		}
		if t.Lease == nil || t.Lease.ID != p.LeaseID || t.Lease.AgentID != actor.id {
			return nil, fail("HUB_LEASE_OWNER_MISMATCH")
		}
		if r.Method == "tasks.complete" {
			return h.complete(tx, t, p, now)
		}
		if r.Method == "tasks.cancelDispatch" {
			if !t.CancelRequested || t.Lease.RunID == "" || t.Lease.CancelRequestID != "" || t.State != "running" && t.State != "unknown" {
				return nil, fail("HUB_TASK_STATE")
			}
			t.Lease.CancelRequestID = engineclient.RequestID()
			return t, putTask(tx, t)
		}
		if r.Method == "tasks.bind" {
			if t.State != "running" && t.State != "unknown" {
				return nil, fail("HUB_TASK_STATE")
			}
			if p.EngineRequestID != t.Lease.EngineRequestID || p.EngineRequestID == "" {
				return nil, fail("HUB_ENGINE_REQUEST_MISMATCH")
			}
			if t.Lease.RunID != "" && t.Lease.RunID != p.RunID {
				return nil, fail("HUB_ENGINE_RUN_MISMATCH")
			}
			t.Lease.RunID = p.RunID
			return t, putTask(tx, t)
		}
		if t.State != "leased" && t.State != "running" {
			return nil, fail("HUB_TASK_STATE")
		}
		if t.Lease.ExpiresAt <= now {
			return nil, fail("HUB_LEASE_EXPIRED")
		}
		if r.Method == "tasks.dispatch" {
			if t.State != "leased" || t.Lease.EngineRequestID != "" {
				return nil, fail("HUB_TASK_STATE")
			}
			t.State = "running"
			t.Lease.EngineRequestID = engineclient.RequestID()
		} else {
			t.Lease.ExpiresAt = now + int64(h.config.LeaseSeconds)*1000
		}
		if err = putTask(tx, t); err != nil {
			return nil, err
		}
		return t, nil
	case "artifacts.put":
		t, err := getTask(tx, r.TeamID, r.ProjectID, p.TaskID)
		if err != nil {
			return nil, err
		}
		if t.Lease == nil || t.Lease.ID != p.LeaseID || t.Lease.AgentID != actor.id {
			return nil, fail("HUB_LEASE_OWNER_MISMATCH")
		}
		body, err := base64.StdEncoding.DecodeString(p.Body)
		if err != nil || int64(len(body)) > h.config.MaxArtifactBytes {
			return nil, fail("HUB_ARTIFACT_BUDGET")
		}
		a := Artifact{ID: id("artifact"), TaskID: t.ID, Name: p.Name, ContentType: p.ContentType, SHA256: digest(body), Size: int64(len(body))}
		if err = h.putObject(a.SHA256, body); err != nil {
			return nil, err
		}
		_, err = tx.Exec("INSERT INTO artifacts VALUES(?,?,?,?)", a.ID, r.TeamID, r.ProjectID, encode(a))
		return a, err
	case "artifacts.get":
		var b []byte
		if err := tx.QueryRow("SELECT body FROM artifacts WHERE id=? AND team=? AND project=?", p.ArtifactID, r.TeamID, r.ProjectID).Scan(&b); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return nil, fail("HUB_NOT_FOUND")
			}
			return nil, err
		}
		var a Artifact
		if err := json.Unmarshal(b, &a); err != nil {
			return nil, err
		}
		if actor.kind == "agent" {
			// Lost upload replies are reconciled from the original artifact.
			// Project grants alone do not expose another machine's archives.
			t, err := getTask(tx, r.TeamID, r.ProjectID, a.TaskID)
			if err != nil {
				return nil, err
			}
			if t.Lease == nil || t.Lease.AgentID != actor.id {
				return nil, fail("HUB_FORBIDDEN")
			}
		}
		body, err := os.ReadFile(filepath.Join(h.config.Root, "objects", a.SHA256))
		if err != nil {
			return nil, err
		}
		if int64(len(body)) != a.Size || digest(body) != a.SHA256 {
			return nil, fail("HUB_ARTIFACT_CHANGED")
		}
		a.Body = base64.StdEncoding.EncodeToString(body)
		return a, nil
	case "versions.publish":
		bytes, err := validateVersionSource(p.Kind, p.Source)
		if err != nil {
			return nil, err
		}
		if bytes > h.config.MaxArtifactBytes {
			return nil, fail("HUB_ARTIFACT_BUDGET")
		}
		v := Version{ID: id("version"), Kind: p.Kind, Name: p.Name, Source: p.Source, SHA256: digest([]byte(p.Source)), CreatedAt: now}
		if p.Kind == "descriptor" || p.Kind == "baseline" {
			v.PublishedBy = actor.id
		}
		_, err = tx.Exec("INSERT INTO versions VALUES(?,?,?,?)", v.ID, r.TeamID, r.ProjectID, encode(v))
		return v, err
	case "versions.get":
		var b []byte
		err := tx.QueryRow("SELECT body FROM versions WHERE id=? AND team=? AND project=?", p.VersionID, r.TeamID, r.ProjectID).Scan(&b)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fail("HUB_NOT_FOUND")
		}
		if err != nil {
			return nil, err
		}
		var v Version
		if err = json.Unmarshal(b, &v); err != nil {
			return nil, err
		}
		return v, ValidateVersion(v)
	case "versions.list":
		xs, err := rowsJSON[Version](tx, "SELECT body FROM versions WHERE team=? AND project=? ORDER BY id", r.TeamID, r.ProjectID)
		if err != nil {
			return nil, err
		}
		for _, version := range xs {
			if err := ValidateVersion(version); err != nil {
				return nil, err
			}
		}
		return map[string]any{"versions": xs}, nil
	case "outbox.list":
		xs, err := rowsJSON[Outbox](tx, "SELECT body FROM outbox WHERE team=? AND project=? ORDER BY id", r.TeamID, r.ProjectID)
		return map[string]any{"events": xs}, err
	case "outbox.ack":
		var b []byte
		err := tx.QueryRow("SELECT body FROM outbox WHERE id=? AND team=? AND project=?", p.EventID, r.TeamID, r.ProjectID).Scan(&b)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fail("HUB_NOT_FOUND")
		}
		if err != nil {
			return nil, err
		}
		var e Outbox
		if err = json.Unmarshal(b, &e); err != nil {
			return nil, err
		}
		e.Acknowledged = true
		_, err = tx.Exec("UPDATE outbox SET body=? WHERE id=?", encode(e), e.ID)
		return map[string]any{"acknowledged": true}, err
	case "requests.get":
		var b []byte
		var team, project string
		err := tx.QueryRow("SELECT team,project,response FROM requests WHERE principal=? AND id=?", actor.id, p.RequestID).Scan(&team, &project, &b)
		if errors.Is(err, sql.ErrNoRows) {
			return map[string]any{"response": nil}, nil
		}
		if err != nil {
			return nil, err
		}
		if team != r.TeamID || project != r.ProjectID {
			return nil, fail("HUB_NOT_FOUND")
		}
		if actor.kind == "agent" {
			err = agentAccess(tx, actor, team, project)
		} else {
			err = access(tx, actor, team, project, false, false)
		}
		if err != nil {
			return nil, err
		}
		return map[string]any{"response": json.RawMessage(b)}, nil
	case "reports.daily":
		day, err := time.Parse("2006-01-02", p.Day)
		if err != nil {
			return nil, fail("HUB_INVALID_PARAMS")
		}
		xs, err := tasks(tx, r.TeamID)
		if err != nil {
			return nil, err
		}
		states := map[string]int{}
		outcomes := map[string]int{}
		total := 0
		for _, t := range xs {
			if t.ProjectID == r.ProjectID && t.CreatedAt >= day.UnixMilli() && t.CreatedAt < day.Add(24*time.Hour).UnixMilli() {
				states[t.State]++
				if t.Outcome != "" {
					outcomes[t.Outcome]++
				}
				total++
			}
		}
		return map[string]any{"day": p.Day, "total": total, "states": states, "outcomes": outcomes}, nil
	}
	return nil, fail("HUB_METHOD_UNSUPPORTED")
}

func (h *Hub) claim(tx *sql.Tx, actor principal, team, project string, now int64) (any, error) {
	rows, err := tx.Query("SELECT body FROM devices WHERE team=? AND agent=? AND busy_lease='' AND last_seen>=? ORDER BY hardware", team, actor.id, now-int64(h.config.HeartbeatSeconds)*1000)
	if err != nil {
		return nil, err
	}
	ds := []Device{}
	for rows.Next() {
		var b []byte
		var d Device
		if err = rows.Scan(&b); err != nil {
			rows.Close()
			return nil, err
		}
		if err = json.Unmarshal(b, &d); err != nil {
			rows.Close()
			return nil, err
		}
		ds = append(ds, d)
	}
	err = rows.Err()
	rows.Close()
	if err != nil {
		return nil, err
	}
	xs, err := tasks(tx, team)
	if err != nil {
		return nil, err
	}
	for _, t := range xs {
		if t.State != "queued" || t.ProjectID != project {
			continue
		}
		var workspace, definition string
		err = tx.QueryRow("SELECT workspace,definition FROM deployments WHERE agent=? AND project=? AND version=?", actor.id, project, t.CaseVersionID).Scan(&workspace, &definition)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		for _, d := range ds {
			if t.Platform != "" && t.Platform != d.Platform || t.HardwareID != "" && t.HardwareID != d.HardwareID {
				continue
			}
			supported := true
			for _, capability := range t.Capabilities {
				if !contains(d.Capabilities, capability) {
					supported = false
					break
				}
			}
			if !supported {
				continue
			}
			t.State = "leased"
			t.Lease = &Lease{ID: id("lease"), AgentID: actor.id, HardwareID: d.HardwareID, DeviceID: d.DeviceID, Platform: d.Platform, RuntimeKind: d.RuntimeKind, WorkspaceID: workspace, DefinitionHash: definition, ExpiresAt: now + int64(h.config.LeaseSeconds)*1000}
			result, e := tx.Exec("UPDATE devices SET busy_lease=? WHERE hardware=? AND busy_lease=''", t.Lease.ID, d.HardwareID)
			if e != nil {
				return nil, e
			}
			n, e := result.RowsAffected()
			if e != nil {
				return nil, e
			}
			if n != 1 {
				return nil, fail("HUB_DEVICE_OWNED")
			}
			if e = putTask(tx, t); e != nil {
				return nil, e
			}
			if e = event(tx, t, "task.leased", now); e != nil {
				return nil, e
			}
			return map[string]any{"task": t}, nil
		}
	}
	return map[string]any{"task": nil}, nil
}
func (h *Hub) complete(tx *sql.Tx, t Task, p params, now int64) (any, error) {
	if t.State == "finished" {
		return nil, fail("HUB_TASK_STATE")
	}
	if p.EngineRequestID != t.Lease.EngineRequestID {
		return nil, fail("HUB_ENGINE_REQUEST_MISMATCH")
	}
	if t.Lease.RunID != "" && p.RunID != t.Lease.RunID {
		return nil, fail("HUB_ENGINE_RUN_MISMATCH")
	}
	if t.Lease.EngineRequestID != "" && p.Outcome != "unknown" && p.Outcome != "rejected" && p.RunID == "" {
		return nil, fail("HUB_ENGINE_RUN_REQUIRED")
	}
	if t.Lease.EngineRequestID == "" && p.Outcome != "rejected" && p.Outcome != "unknown" {
		return nil, fail("HUB_ENGINE_REQUEST_REQUIRED")
	}
	if p.Outcome == "rejected" && t.Lease.EngineRequestID != "" {
		return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
	}
	if p.Outcome == "completed" || p.Outcome == "failed" {
		var proof struct {
			Run              json.RawMessage `json:"run"`
			ReportArtifactID string          `json:"reportArtifactId"`
		}
		if err := json.Unmarshal(p.Result, &proof); err != nil {
			return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
		}
		run, err := readRun(proof.Run)
		if err != nil || run.SealedAt == "" || run.RunID != p.RunID || !runMatchesLease(run, t.Lease) {
			return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
		}
		if (run.Verdict.ExitCode == 0) != (p.Outcome == "completed") {
			return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
		}
		var report *contracts.RunReport
		if proof.ReportArtifactID != "" {
			var body []byte
			if err = tx.QueryRow("SELECT body FROM artifacts WHERE id=? AND team=? AND project=?", proof.ReportArtifactID, t.TeamID, t.ProjectID).Scan(&body); err != nil {
				return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
			}
			var artifact Artifact
			if err = json.Unmarshal(body, &artifact); err != nil {
				return nil, err
			}
			if artifact.TaskID != t.ID || artifact.Name != "report.json" || artifact.ContentType != "application/json" {
				return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
			}
			raw, err := os.ReadFile(filepath.Join(h.config.Root, "objects", artifact.SHA256))
			if err != nil || int64(len(raw)) != artifact.Size || digest(raw) != artifact.SHA256 {
				return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
			}
			decoded, err := readRunReport(raw, run)
			if err != nil {
				return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
			}
			report = &decoded
		}
		if !runDeviceReleaseProven(run, t.Lease.DeviceID, report) {
			return nil, fail("HUB_ENGINE_PROOF_REQUIRED")
		}
	}
	t.Lease.RunID = p.RunID
	t.Outcome = p.Outcome
	t.Result = p.Result
	if p.Outcome == "unknown" {
		t.State = "unknown"
	} else {
		t.State = "finished"
		result, err := tx.Exec("UPDATE devices SET busy_lease='' WHERE hardware=? AND busy_lease=?", t.Lease.HardwareID, t.Lease.ID)
		if err != nil {
			return nil, err
		}
		n, err := result.RowsAffected()
		if err != nil {
			return nil, err
		}
		if n != 1 {
			return nil, fail("HUB_DEVICE_OWNED")
		}
	}
	if err := putTask(tx, t); err != nil {
		return nil, err
	}
	return t, event(tx, t, "task."+p.Outcome, now)
}
func (h *Hub) putObject(hash string, body []byte) error {
	dir := filepath.Join(h.config.Root, "objects")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	path := filepath.Join(dir, hash)
	if b, err := os.ReadFile(path); err == nil {
		if digest(b) != hash {
			return fail("HUB_ARTIFACT_CHANGED")
		}
		return nil
	} else if !os.IsNotExist(err) {
		return err
	}
	f, err := os.CreateTemp(dir, "upload-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(body); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	if err = os.Rename(f.Name(), path); err != nil {
		return err
	}
	d, err := os.Open(dir)
	if err != nil {
		return err
	}
	defer d.Close()
	return d.Sync()
}
