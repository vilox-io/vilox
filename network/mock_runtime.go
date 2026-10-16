package network

import "fmt"

// Scene activation starts a new evidence window; rule switches preserve it.
// In-flight transactions retain their original configuration and records.
func (s *Service) currentFlow(f *Flow) bool {
	return f.CaptureGeneration == s.generation && f.ScopeGeneration == s.clientGenerations[f.ClientAddress]
}

func (s *Service) currentFlows() ([]*Flow, int) {
	flows := make([]*Flow, 0)
	inflight := 0
	for _, f := range s.flows {
		if s.currentFlow(f) {
			flows = append(flows, f)
			if f.active {
				inflight++
			}
		}
	}
	return flows, inflight
}

func ruleEndpoints(scene Scene) map[string]map[string]any {
	result := make(map[string]map[string]any, len(scene.Rules))
	for _, rule := range scene.Rules {
		result[rule.ID] = map[string]any{"host": rule.Host, "path": rule.Path, "method": rule.Method, "enabled": rule.Enabled == nil || *rule.Enabled}
	}
	return result
}

// A global diagnostic view can contain several client-specific scenes. An ID
// with conflicting endpoints has no single host attribution; scoped views do.
func (s *Service) globalRuleEndpoints() map[string]map[string]any {
	result := ruleEndpoints(s.scene)
	conflicts := map[string]bool{}
	for _, scene := range s.clientScenes {
		for id, endpoint := range ruleEndpoints(scene) {
			previous, exists := result[id]
			if conflicts[id] {
				continue
			}
			if exists && (previous["host"] != endpoint["host"] || previous["path"] != endpoint["path"] || previous["method"] != endpoint["method"] || previous["enabled"] != endpoint["enabled"]) {
				delete(result, id)
				conflicts[id] = true
			} else {
				result[id] = endpoint
			}
		}
	}
	return result
}

func (s *Service) sceneForClient(client string) Scene {
	if scene, exists := s.clientScenes[client]; exists {
		return scene
	}
	return s.scene
}

func (s *Service) resetClientWindow(client string) {
	s.clientGenerations[client]++
	if s.evidence != nil {
		retained := s.interceptionFailures[:0]
		for _, failure := range s.interceptionFailures {
			if failure.ClientAddress != client {
				retained = append(retained, failure)
			}
		}
		s.interceptionFailures = retained
		for key, failure := range s.interceptionOverflows {
			if failure.ClientAddress == client {
				delete(s.interceptionOverflows, key)
			}
		}
	}
	if failure := s.archiveErrorsByClient[client]; failure != "" {
		s.historyArchiveError = failure
	}
	delete(s.archiveErrorsByClient, client)
	s.knownClients[client] = true
}

// ActivateForClient changes only one exact TCP peer's Mock rules. Other devices
// keep their own active configuration and evidence window on the same listener.
type ActivationReceipt struct {
	ScenarioID            string `json:"scenarioId"`
	CaptureGeneration     uint64 `json:"captureGeneration"`
	ScopeGeneration       uint64 `json:"scopeGeneration"`
	ConfigurationRevision uint64 `json:"configurationRevision"`
}

type preparedScene struct {
	scene      Scene
	profile    ProtocolProfile
	schemaHash string
}

// Preparation never changes a live client's rules or evidence. Ready presets
// stay immutable for this worker's lifetime; activation only selects one.
func (s *Service) PrepareScene(scene Scene) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if scene.ID == "" {
		return fmt.Errorf("prepared scenario requires an identity")
	}
	if _, exists := s.preparedScenes[scene.ID]; exists {
		return fmt.Errorf("prepared scenario identity is immutable")
	}
	ready, profile, err := s.prepareSceneLocked(scene)
	if err != nil {
		return err
	}
	hash := ""
	if s.Registry != nil {
		hash = s.Registry.Hash
	}
	if s.preparedScenes == nil {
		s.preparedScenes = map[string]preparedScene{}
	}
	s.preparedScenes[scene.ID] = preparedScene{ready, profile, hash}
	return nil
}

func (s *Service) ActivatePreparedForClient(rawClient, scenarioID string) (ActivationReceipt, error) {
	client, err := normalizeScopeClient(rawClient)
	if err != nil {
		return ActivationReceipt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peerSessions[client] != nil {
		return ActivationReceipt{}, fmt.Errorf("peer configuration is session-owned")
	}
	ready, exists := s.preparedScenes[scenarioID]
	if !exists {
		return ActivationReceipt{}, fmt.Errorf("unknown prepared scenario")
	}
	hash := ""
	if s.Registry != nil {
		hash = s.Registry.Hash
	}
	if hash != ready.schemaHash {
		return ActivationReceipt{}, fmt.Errorf("prepared scenario schema changed")
	}
	return s.activateClientLocked(client, ready.scene, ready.profile), nil
}

func (s *Service) ActivateForClient(rawClient string, scene Scene) error {
	_, err := s.ActivateForClientWithReceipt(rawClient, scene)
	return err
}

// The ACK and evidence window are committed under the same configuration lock.
func (s *Service) ActivateForClientWithReceipt(rawClient string, scene Scene) (ActivationReceipt, error) {
	client, err := normalizeScopeClient(rawClient)
	if err != nil {
		return ActivationReceipt{}, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.peerSessions[client] != nil {
		return ActivationReceipt{}, fmt.Errorf("peer configuration is session-owned")
	}
	prepared, profile, err := s.prepareSceneLocked(scene)
	if err != nil {
		return ActivationReceipt{}, err
	}
	return s.activateClientLocked(client, prepared, profile), nil
}

func (s *Service) activateClientLocked(client string, prepared Scene, profile ProtocolProfile) ActivationReceipt {
	s.resetClientWindow(client)
	s.configurationRevision++
	s.clientScenes[client], s.clientProfiles[client] = prepared, profile
	s.clientScenarios[client] = prepared.ID
	return ActivationReceipt{prepared.ID, s.generation, s.clientGenerations[client], s.configurationRevision}
}

// Rule definitions remain prepared when disabled. New requests observe one
// atomic configuration; responses already in progress finish with their old rule.
type RuleSwitch struct {
	RuleID  string `json:"ruleId"`
	Enabled *bool  `json:"enabled"`
}

func (s *Service) SetRuleEnabled(id string, enabled bool, rawClient string) error {
	return s.SetRulesEnabled([]RuleSwitch{{RuleID: id, Enabled: &enabled}}, rawClient)
}

// A batch can disable one preset and enable another for the same endpoint
// without a transient live-response gap or conflicting active Mock rules.
func (s *Service) SetRulesEnabled(changes []RuleSwitch, rawClient string) error {
	client := ""
	if rawClient != "" {
		var err error
		client, err = normalizeScopeClient(rawClient)
		if err != nil {
			return err
		}
	}
	if len(changes) == 0 {
		return fmt.Errorf("at least one rule switch is required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if client == "" && len(s.peerSessions) > 0 || s.peerSessions[client] != nil {
		return fmt.Errorf("configuration is session-owned")
	}
	return s.setRulesEnabledLocked(changes, client)
}
func (s *Service) setRulesEnabledLocked(changes []RuleSwitch, client string) error {
	if len(changes) == 0 {
		return fmt.Errorf("at least one rule switch is required")
	}
	scene := s.sceneForClient(client)
	scene.Rules = append([]Rule(nil), scene.Rules...)
	seen := map[string]bool{}
	for _, change := range changes {
		if change.RuleID == "" || change.Enabled == nil || seen[change.RuleID] {
			return fmt.Errorf("rule switch requires one unique ruleId and explicit enabled state")
		}
		seen[change.RuleID] = true
		found := false
		for i := range scene.Rules {
			if scene.Rules[i].ID == change.RuleID {
				enabled := *change.Enabled
				scene.Rules[i].Enabled = &enabled
				found = true
				break
			}
		}
		if !found {
			return fmt.Errorf("unknown Mock rule %q", change.RuleID)
		}
	}

	prepared, profile, err := s.prepareSceneLocked(scene)
	if err != nil {
		return err
	}
	s.configurationRevision++
	if client == "" {
		s.scene, s.profile = prepared, profile
	} else {
		s.knownClients[client] = true
		s.clientScenes[client], s.clientProfiles[client] = prepared, profile
	}

	return nil
}

func (s *Service) SnapshotHistory(rawClient string) (map[string]any, error) {
	client := ""
	if rawClient != "" {
		var err error
		client, err = normalizeScopeClient(rawClient)
		if err != nil {
			return nil, err
		}
	}
	s.mu.Lock()
	failures := append([]InterceptionFailure(nil), s.interceptionFailures...)
	for _, f := range s.interceptionOverflows {
		failures = append(failures, *f)
	}
	flows := cloneFlows(s.flows, client)
	inflight := s.inflight
	if client != "" {
		inflight = s.inflightByClient[client]
	}
	generation := s.generation
	archiveError := s.archiveError
	historyError := s.historyArchiveError
	evidence := s.evidence
	var watermark uint64
	if evidence != nil {
		watermark = evidence.watermark()
	}
	s.mu.Unlock()
	if evidence != nil {
		evidence.barrier(watermark)
		var err error
		flows, err = evidence.read(0, nil, client, true, true)
		if err == nil {
			failures, err = evidence.readFailures(client)
		}
		if err != nil {
			return nil, err
		}
	}
	return map[string]any{"flows": flows, "inflight": inflight, "interceptionFailures": failures, "archiveError": archiveError, "historyArchiveError": historyError, "captureGeneration": generation, "scope": "retained-history"}, nil
}
