package recording

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"maps"
	"strconv"
	"strings"
	"sync"
	"time"
)

type Session struct {
	Target
	AppID       string `json:"appId,omitempty"`
	RecordingID string `json:"recordingId"`
	WorkspaceID string `json:"workspaceId"`
	DeviceID    string `json:"deviceId"`
	StartedAt   string `json:"startedAt"`
	State       string `json:"state"`
	Error       string `json:"error,omitempty"`
	Steps       []Step `json:"steps"`
	Skipped     []Skip `json:"skipped"`
}

// An existing recording target is the exact file the caller reviewed.
type Target struct {
	Path     string `json:"path,omitempty"`
	FromStep int    `json:"fromStep,omitempty"`
	Version  string `json:"-"`
	Source   string `json:"-"`
}

type Skip struct {
	Action string `json:"action"`
	Reason string `json:"reason"`
}

const (
	StatePreparing = "preparing"
	StateRecording = "recording"
	StateFailed    = "failed"
)

type Manager struct {
	mu           sync.Mutex
	sessions     map[string]Session
	active       map[string]string
	preparations map[string]*preparation
	emit         func(event map[string]any)
}

type preparation struct {
	cancel context.CancelFunc
	done   chan struct{}
}

func NewManager() *Manager {
	return &Manager{
		sessions:     map[string]Session{},
		active:       map[string]string{},
		preparations: map[string]*preparation{},
	}
}

var Default = NewManager()

func (m *Manager) SetEmit(emit func(event map[string]any)) {
	m.mu.Lock()
	m.emit = emit
	m.mu.Unlock()
}

func activeKey(workspace, device string) string { return workspace + "\x00" + device }

func newRecordingID() (string, error) {
	var suffix [8]byte
	if _, err := rand.Read(suffix[:]); err != nil {
		return "", err
	}
	return "recording-" + hex.EncodeToString(suffix[:]), nil
}

func (m *Manager) Start(workspace, device, appID string, target Target) (Session, context.Context, error) {
	if workspace == "" || device == "" {
		return Session{}, nil, errors.New("RECORDING_DEVICE_REQUIRED")
	}
	if target.FromStep < -1 {
		return Session{}, nil, errors.New("RECORDING_FROM_STEP_INVALID")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if id := m.active[activeKey(workspace, device)]; id != "" {
		return Session{}, nil, errors.New("RECORDING_ALREADY_ACTIVE")
	}
	id, err := newRecordingID()
	if err != nil {
		return Session{}, nil, err
	}
	state := StateRecording
	ctx := context.Background()
	if target.FromStep >= 0 {
		state = StatePreparing
		var cancel context.CancelFunc
		ctx, cancel = context.WithCancel(context.Background())
		m.preparations[id] = &preparation{cancel: cancel, done: make(chan struct{})}
	}
	session := Session{
		RecordingID: id, WorkspaceID: workspace, DeviceID: device, Target: target, AppID: appID,
		StartedAt: time.Now().UTC().Format(time.RFC3339Nano),
		State:     state, Steps: []Step{}, Skipped: []Skip{},
	}
	m.sessions[id] = session
	m.active[activeKey(workspace, device)] = id
	return session, ctx, nil
}

// FinishPreparation records the background prefix result, releases any Stop
// waiting for it, and emits the state transition on the engine event stream.
// The session transition is a no-op when the recording was already stopped.
func (m *Manager) FinishPreparation(workspace, id string, failure error) {
	m.mu.Lock()
	prep := m.preparations[id]
	if prep != nil {
		prep.cancel()
		delete(m.preparations, id)
		close(prep.done)
	}
	session, ok := m.sessions[id]
	if !ok || session.WorkspaceID != workspace || session.State != StatePreparing {
		m.mu.Unlock()
		return
	}
	if failure != nil {
		session.State = StateFailed
		session.Error = failure.Error()
	} else {
		session.State = StateRecording
	}
	m.sessions[id] = session
	emit := m.emit
	m.mu.Unlock()
	if emit == nil {
		return
	}
	event := map[string]any{
		"type":        "case.record",
		"workspaceId": session.WorkspaceID,
		"deviceId":    session.DeviceID,
		"recordingId": session.RecordingID,
		"state":       session.State,
	}
	if failure != nil {
		event["error"] = session.Error
	}
	emit(event)
}

// Status reads the prefix outcome independently of the event stream.
func (m *Manager) Status(workspace, id string) (string, string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	session, ok := m.sessions[id]
	if !ok || session.WorkspaceID != workspace {
		return "", "", errors.New("RECORDING_NOT_FOUND")
	}
	return session.State, session.Error, nil
}

// Capture appends one successful device action to the workspace's active recording.
func (m *Manager) Capture(workspace, device, action string, params map[string]any) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.active[activeKey(workspace, device)]
	if id == "" {
		return
	}
	session, ok := m.sessions[id]
	if !ok || session.State != StateRecording {
		return
	}
	step, err := stepFromAction(action, params)
	if err != nil {
		session.Skipped = append(session.Skipped, Skip{Action: action, Reason: err.Error()})
		m.sessions[id] = session
		return
	}
	step.Index = len(session.Steps)
	session.Steps = append(session.Steps, step)
	m.sessions[id] = session
}

// Skip records why a successful device action was left out of the active
// recording so the saved case cannot silently replay incomplete parameters.
func (m *Manager) Skip(workspace, device, action, reason string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	id := m.active[activeKey(workspace, device)]
	if id == "" {
		return
	}
	session, ok := m.sessions[id]
	if !ok || session.State != StateRecording {
		return
	}
	session.Skipped = append(session.Skipped, Skip{Action: action, Reason: reason})
	m.sessions[id] = session
}

func (m *Manager) Stop(workspace, id string) (Session, error) {
	m.mu.Lock()
	session, ok := m.sessions[id]
	if !ok || session.WorkspaceID != workspace {
		m.mu.Unlock()
		return Session{}, errors.New("RECORDING_NOT_FOUND")
	}
	delete(m.sessions, id)
	prep := m.preparations[id]
	m.mu.Unlock()
	if prep != nil {
		prep.cancel()
		<-prep.done
	}
	// Keep the active slot while the prefix unwinds so no new recording can
	// race with the device and capture resources it is still releasing.
	m.mu.Lock()
	key := activeKey(session.WorkspaceID, session.DeviceID)
	if m.active[key] == id {
		delete(m.active, key)
	}
	m.mu.Unlock()
	return session, nil
}

func (m *Manager) Active() bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active) != 0
}

func (m *Manager) WorkspaceActive(workspace string) bool {
	if workspace == "" {
		return false
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	for key := range m.active {
		if strings.HasPrefix(key, workspace+"\x00") {
			return true
		}
	}
	return false
}

func stepFromAction(action string, params map[string]any) (Step, error) {
	values := maps.Clone(params)
	if values == nil {
		values = map[string]any{}
	}
	app := values["app"]
	selector, _ := values["selector"].(map[string]any)
	step := Step{Operation: action, Params: map[string]any{}}
	switch action {
	case "tap", "click", "longPress":
		if selector == nil {
			if x, y, ok := coordinate(values); ok {
				if action == "longPress" {
					return Step{}, errors.New("RECORDING_POINT_LONG_PRESS_UNSUPPORTED")
				}
				step.Operation = "tapPoint"
				step.Params["x"] = x
				step.Params["y"] = y
				return step, nil
			}
			return Step{}, errors.New("RECORDING_TARGET_UNAVAILABLE")
		}
		step.Operation = "tap"
		if action == "longPress" {
			step.Operation = "longPress"
			if duration, ok := values["durationMs"]; ok {
				step.Params["durationMs"] = duration
			}
		}
		step.Params["selector"] = selector
		if app != nil {
			step.Params["app"] = app
		}
	case "type":
		text, ok := values["text"].(string)
		if !ok {
			return Step{}, errors.New("RECORDING_TEXT_REQUIRED")
		}
		if selector == nil {
			selector = map[string]any{"focused": true}
		}
		step.Params["selector"] = selector
		step.Params["text"] = text
		step.Params["replace"] = values["replace"] == true
		if app != nil {
			step.Params["app"] = app
		}
	case "scroll":
		direction, _ := values["direction"].(string)
		if app == nil {
			app = values["expectedApp"]
		}
		return ScrollStep(selector, direction, app)
	case "key":
		key, ok := values["key"].(string)
		if !ok || key == "" {
			return Step{}, errors.New("RECORDING_KEY_REQUIRED")
		}
		step.Params["key"] = sdkKey(key)
	case "back", "home":
		step.Operation = "key"
		step.Params["key"] = sdkKey(action)
	case "swipe":
		swipe := map[string]any{}
		if from, ok := values["from"]; ok {
			swipe["from"] = from
		} else if value, ok := point(values["x"], values["y"]); ok {
			swipe["from"] = value
		}
		if target, ok := values["to"]; ok {
			if value, valid := swipeTarget(target); valid {
				swipe["to"] = value
			}
		}
		if duration, ok := values["durationMs"]; ok {
			swipe["durationMs"] = duration
		}
		if swipe["from"] == nil || swipe["to"] == nil {
			return Step{}, errors.New("RECORDING_SWIPE_REQUIRED")
		}
		step.Params = swipe
	case "launch", "terminate", "stop":
		if action == "stop" {
			step.Operation = "terminate"
		}
		step.Params = map[string]any{}
		for key, value := range values {
			switch key {
			case "appId", "app":
				step.Params["app"] = value
			case "arguments", "abilityName":
				step.Params[key] = value
			}
		}
	default:
		return Step{}, errors.New("RECORDING_OPERATION_UNSUPPORTED")
	}
	return step, nil
}

func sdkKey(key string) string {
	switch key {
	case "back":
		return "Back"
	case "home":
		return "Home"
	case "enter":
		return "Enter"
	case "escape":
		return "Escape"
	case "backspace":
		return "Backspace"
	}
	return key
}

func point(x, y any) ([]float64, bool) {
	first, firstOK := numberValue(x)
	second, secondOK := numberValue(y)
	if !firstOK || !secondOK {
		return nil, false
	}
	return []float64{first, second}, true
}

func coordinate(values map[string]any) (float64, float64, bool) {
	x, xOK := numberValue(values["x"])
	y, yOK := numberValue(values["y"])
	return x, y, xOK && yOK
}

func numberValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		number, err := typed.Float64()
		return number, err == nil
	}
	return 0, false
}

func swipeTarget(value any) ([]float64, bool) {
	if text, ok := value.(string); ok {
		parts := strings.Split(text, ",")
		if len(parts) != 2 {
			return nil, false
		}
		x, firstErr := strconv.ParseFloat(strings.TrimSpace(parts[0]), 64)
		y, secondErr := strconv.ParseFloat(strings.TrimSpace(parts[1]), 64)
		if firstErr != nil || secondErr != nil {
			return nil, false
		}
		return []float64{x, y}, true
	}
	if array, ok := value.([]any); ok && len(array) == 2 {
		x, firstOK := numberValue(array[0])
		y, secondOK := numberValue(array[1])
		if firstOK && secondOK {
			return []float64{x, y}, true
		}
	}
	return nil, false
}
