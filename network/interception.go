package network

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/elazarl/goproxy"
)

// InterceptionFailure records connections that failed before an HTTP request
// existed. Host and classification are retained; raw errors and URLs are not.
type InterceptionFailure struct {
	ID          string `json:"id"`
	ScenarioID  string `json:"scenarioId"`
	Attribution string `json:"attribution"`
	Host        string `json:"host"`
	Kind        string `json:"kind"`
	Reason      string `json:"reason"`
	FirstAt     string `json:"firstAt"`
	LastAt      string `json:"lastAt"`
	Count       int    `json:"count"`
}

type interceptionLogger struct {
	service  *Service
	delegate goproxy.Logger
}

func (l interceptionLogger) Printf(format string, args ...any) {
	// The pinned goproxy dependency emits this through its public Logger
	// interface after client-facing HandshakeContext fails. A real TLS fixture
	// verifies the integration, so upstream log-contract drift fails a test.
	if format == "[%03d] WARN: Cannot handshake client %v %v\n" && len(args) == 3 {
		host, _ := args[1].(string)
		reason := "handshake_failed"
		message := fmt.Sprint(args[2])
		for _, marker := range []string{"tls: unknown certificate", "tls: bad certificate", "tls: unknown certificate authority"} {
			if strings.Contains(message, marker) {
				reason = "certificate_rejected"
				break
			}
		}
		l.service.recordInterceptionFailure(host, reason)
	}
	l.delegate.Printf(format, args...)
}

func interceptionHost(raw string) string {
	u, err := url.Parse("https://" + raw)
	if err != nil || u.Hostname() == "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" || len(u.Host) > 260 || strings.ContainsAny(u.Host, "\r\n\x00") {
		return ""
	}
	return strings.ToLower(u.Host)
}

func (s *Service) recordInterceptionFailure(rawHost, reason string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	host := interceptionHost(rawHost)
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var failure *InterceptionFailure
	for i := range s.interceptionFailures {
		f := &s.interceptionFailures[i]
		if f.Host == host && f.Reason == reason {
			failure = f
			break
		}
	}
	if failure == nil {
		if len(s.interceptionFailures) >= 128 {
			s.droppedInterceptionFailures++
			if s.interceptionOverflow == nil {
				s.interceptionOverflow = &InterceptionFailure{ID: randomID(), ScenarioID: s.scene.ID, Attribution: "failure_time_only", Kind: "tls_handshake", Reason: "diagnostic_limit", FirstAt: now}
			}
			failure = s.interceptionOverflow
		} else {
			s.interceptionFailures = append(s.interceptionFailures, InterceptionFailure{ID: randomID(), ScenarioID: s.scene.ID, Attribution: "failure_time_only", Host: host, Kind: "tls_handshake", Reason: reason, FirstAt: now})
			failure = &s.interceptionFailures[len(s.interceptionFailures)-1]
		}
	}
	failure.Count++
	failure.LastAt = now
	if s.archiveDir == "" {
		return
	}
	b, err := json.Marshal(failure)
	if err == nil {
		name := filepath.Join(s.archiveDir, "intercept_"+failure.ID+".json")
		err = os.WriteFile(name+".tmp", b, 0600)
		if err == nil {
			err = os.Rename(name+".tmp", name)
		}
	}
	if err != nil {
		s.archiveError = "interception failure archive could not be persisted"
	}
}

func (s *Service) interceptionSnapshot() []InterceptionFailure {
	result := append([]InterceptionFailure{}, s.interceptionFailures...)
	if s.interceptionOverflow != nil {
		result = append(result, *s.interceptionOverflow)
	}
	return result
}
