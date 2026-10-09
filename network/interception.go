package network

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/elazarl/goproxy"
)

// InterceptionFailure records connections that failed before an HTTP request
// existed. Host and classification are retained; raw errors and URLs are not.
type InterceptionFailure struct {
	ID            string `json:"id"`
	ScenarioID    string `json:"scenarioId"`
	Attribution   string `json:"attribution"`
	Host          string `json:"host"`
	Kind          string `json:"kind"`
	Reason        string `json:"reason"`
	FirstAt       string `json:"firstAt"`
	LastAt        string `json:"lastAt"`
	Count         int    `json:"count"`
	ClientAddress string `json:"clientAddress,omitempty"`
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
		l.service.recordInterceptionFailure(host, reason, l.service.connectClient(args[0]))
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

func proxySession(value any) (uint16, bool) {
	text := fmt.Sprint(value)
	parsed, err := strconv.ParseUint(text, 10, 16)
	return uint16(parsed), err == nil
}

func (s *Service) rememberConnectClient(session int64, remote string) {
	client := normalizedClientAddress(remote)
	if client == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	for id, record := range s.connectClients {
		if now.Sub(record.at) > 2*time.Minute {
			delete(s.connectClients, id)
		}
	}
	id := uint16(session & 0xffff)
	if existing, ok := s.connectClients[id]; ok && now.Sub(existing.at) <= 2*time.Minute && existing.address != client {
		// goproxy exposes only the low 16 bits in its public logger format. A
		// collision across peers is deliberately unattributed rather than guessed.
		s.connectClients[id] = connectClient{address: "", at: now}
	} else {
		s.connectClients[id] = connectClient{address: client, at: now}
	}
}

func (s *Service) connectClient(value any) string {
	id, ok := proxySession(value)
	if !ok {
		return ""
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	record, exists := s.connectClients[id]
	delete(s.connectClients, id)
	if !exists || time.Since(record.at) > 2*time.Minute {
		return ""
	}
	return record.address
}

func (s *Service) recordInterceptionFailure(rawHost, reason, clientAddress string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	host := interceptionHost(rawHost)
	scenarioID := s.scene.ID
	if scoped := s.clientScenarios[clientAddress]; scoped != "" {
		scenarioID = scoped
	}
	now := time.Now().UTC().Format(time.RFC3339Nano)
	var failure *InterceptionFailure
	peer := clientAddress
	if !s.knownClients[peer] {
		peer = ""
	}
	retained := 0
	for i := range s.interceptionFailures {
		f := &s.interceptionFailures[i]
		bucket := f.ClientAddress
		if !s.knownClients[bucket] {
			bucket = ""
		}
		if bucket == peer {
			retained++
		}
		if f.Host == host && f.Reason == reason && f.ClientAddress == clientAddress && f.ScenarioID == scenarioID {
			failure = f
			break
		}
	}
	if failure == nil {
		if retained >= 128 {
			s.droppedInterceptionFailures++
			if peer == "" {
				scenarioID = s.scene.ID
			}
			if s.interceptionOverflows[peer] == nil {
				// Keep one bounded diagnostic per registered peer. A noisy device
				// cannot turn another device's complete evidence into unknown results.
				s.interceptionOverflows[peer] = &InterceptionFailure{ID: randomID(), ScenarioID: scenarioID, Attribution: "failure_time_only", Kind: "tls_handshake", Reason: "diagnostic_limit", FirstAt: now, ClientAddress: peer}
			}
			failure = s.interceptionOverflows[peer]
		} else {
			s.interceptionFailures = append(s.interceptionFailures, InterceptionFailure{ID: randomID(), ScenarioID: scenarioID, Attribution: "failure_time_only", Host: host, Kind: "tls_handshake", Reason: reason, FirstAt: now, ClientAddress: clientAddress})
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
		s.recordArchiveError(clientAddress, "interception failure archive could not be persisted")
	}
}

func (s *Service) interceptionSnapshot() []InterceptionFailure {
	result := append([]InterceptionFailure{}, s.interceptionFailures...)
	peers := make([]string, 0, len(s.interceptionOverflows))
	for peer := range s.interceptionOverflows {
		peers = append(peers, peer)
	}
	sort.Strings(peers)
	for _, peer := range peers {
		result = append(result, *s.interceptionOverflows[peer])
	}
	return result
}

// Unknown-client handshake failures are counted as unassigned for every
// scoped consumer. Omitting them could turn a missing request into a false
// zero-event pass.
func (s *Service) interceptionSnapshotForClient(client string) ([]InterceptionFailure, int) {
	result := make([]InterceptionFailure, 0)
	unassigned := 0
	for _, failure := range s.interceptionFailures {
		if failure.ClientAddress == client {
			result = append(result, failure)
		} else if !s.knownClients[failure.ClientAddress] {
			unassigned += failure.Count
		}
	}
	if overflow := s.interceptionOverflows[client]; overflow != nil {
		result = append(result, *overflow)
		unassigned += overflow.Count
	}
	if overflow := s.interceptionOverflows[""]; overflow != nil {
		unassigned += overflow.Count
	}
	return result, unassigned
}
