package network

import (
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	bolt "go.etcd.io/bbolt"
	"regexp"
	"time"
)

type SessionIdentity struct {
	ID         string `json:"sessionId"`
	Owner      string `json:"ownerId"`
	Client     string `json:"client"`
	Token      string `json:"token"`
	SchemaHash string `json:"schemaHash"`
}
type SessionReceipt struct {
	ID                    string `json:"sessionId"`
	Owner                 string `json:"ownerId"`
	Client                string `json:"client"`
	State                 string `json:"state"`
	SchemaHash            string `json:"schemaHash"`
	ConfigurationRevision uint64 `json:"configurationRevision"`
	RestoredHash          string `json:"restoredHash,omitempty"`
	BaselineHash          string `json:"baselineHash"`
}
type PeerSession struct {
	identity         SessionIdentity
	originalScene    *Scene
	originalProfile  ProtocolProfile
	originalScenario string
	presets          map[string]preparedScene
	presetHashes     map[string]string
	receipt          SessionReceipt
	read             *EvidenceRead
	readId           string
	readMetadata     map[string]any
	readTimeout      *time.Timer
}

func sessionHash(raw string) string {
	hash := sha256.Sum256([]byte(raw))
	return hex.EncodeToString(hash[:])
}
func validSessionIdentity(input SessionIdentity) error {
	identifier := regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,159}$`)
	if !identifier.MatchString(input.ID) || !identifier.MatchString(input.Owner) || len(input.Token) != 64 || input.SchemaHash != "" && !regexp.MustCompile(`^[a-f0-9]{64}$`).MatchString(input.SchemaHash) {
		return fmt.Errorf("session requires exact identity, owner and private capability")
	}
	if _, err := hex.DecodeString(input.Token); err != nil {
		return fmt.Errorf("invalid session capability")
	}
	return nil
}
func (s *Service) sessionLocked(input SessionIdentity) (*PeerSession, error) {
	peer := s.peerSessions[input.Client]
	if peer == nil || peer.identity.ID != input.ID || peer.identity.Owner != input.Owner || subtle.ConstantTimeCompare([]byte(peer.identity.Token), []byte(input.Token)) != 1 {
		return nil, fmt.Errorf("session ownership differs")
	}
	if input.SchemaHash != peer.identity.SchemaHash {
		return nil, fmt.Errorf("session schema identity differs")
	}
	return peer, nil
}
func (s *Service) activeSessionLocked(input SessionIdentity) (*PeerSession, error) {
	peer, err := s.sessionLocked(input)
	if err != nil {
		return nil, err
	}
	if peer.receipt.State != "active" {
		return nil, fmt.Errorf("session release remains pending; only release retry is permitted")
	}
	return peer, nil
}
func (s *Service) saveSession(peer *PeerSession) error {
	if s.evidence == nil {
		return nil
	}
	raw, err := json.Marshal(struct {
		Receipt   SessionReceipt `json:"receipt"`
		TokenHash string         `json:"tokenHash"`
	}{peer.receipt, sessionHash(peer.identity.Token)})
	if err != nil {
		return err
	}
	return s.evidence.db.Update(func(tx *bolt.Tx) error {
		return tx.Bucket([]byte("control")).Put([]byte("session/"+peer.identity.ID), raw)
	})
}

func (s *Service) AcquireSession(input SessionIdentity) (SessionReceipt, error) {
	if err := validSessionIdentity(input); err != nil {
		return SessionReceipt{}, err
	}
	client, err := normalizeScopeClient(input.Client)
	if err != nil {
		return SessionReceipt{}, err
	}
	input.Client = client
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	var used bool
	if s.evidence != nil {
		err = s.evidence.db.View(func(tx *bolt.Tx) error {
			used = tx.Bucket([]byte("control")).Get([]byte("session/"+input.ID)) != nil
			return nil
		})
		if err != nil {
			return SessionReceipt{}, err
		}
	}
	s.mu.Lock()
	if existing := s.peerSessions[client]; existing != nil {
		peer, err := s.sessionLocked(input)
		s.mu.Unlock()
		if err != nil {
			return SessionReceipt{}, err
		}
		if err = s.saveSession(peer); err != nil {
			return SessionReceipt{}, err
		}
		return peer.receipt, nil
	}
	if s.Registry != nil && s.Registry.Hash != input.SchemaHash || s.Registry == nil && input.SchemaHash != "" {
		s.mu.Unlock()
		return SessionReceipt{}, fmt.Errorf("proxy schema differs from the requested binding")
	}

	if used {
		s.mu.Unlock()
		return SessionReceipt{}, fmt.Errorf("session identity was already used")
	}
	peer := &PeerSession{identity: input, originalProfile: s.clientProfiles[client], originalScenario: s.clientScenarios[client], presets: map[string]preparedScene{}, presetHashes: map[string]string{}}
	if scene, exists := s.clientScenes[client]; exists {
		copy := scene
		peer.originalScene = &copy
	}
	if s.peerSessions == nil {
		s.peerSessions = map[string]*PeerSession{}
	}
	s.peerSessions[client] = peer
	s.activateClientLocked(client, Scene{ID: input.ID, ProfileID: "core", Rules: []Rule{}}, s.profiles["core"])
	raw, _ := json.Marshal(struct {
		Scene    *Scene
		Scenario string
	}{peer.originalScene, peer.originalScenario})
	peer.receipt = SessionReceipt{ID: input.ID, Owner: input.Owner, Client: client, State: "active", SchemaHash: input.SchemaHash, ConfigurationRevision: s.configurationRevision, BaselineHash: sessionHash(string(raw))}
	s.mu.Unlock()
	if err = s.saveSession(peer); err != nil {
		return SessionReceipt{}, err
	}
	return peer.receipt, nil
}

func (s *Service) PrepareSession(input SessionIdentity, scene Scene) error {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	peer, err := s.activeSessionLocked(input)
	if err != nil {
		return err
	}
	if scene.ID == "" {
		return fmt.Errorf("scenario identity required")
	}
	raw, err := json.Marshal(scene)
	if err != nil {
		return err
	}
	hash := sessionHash(string(raw))
	if _, exists := peer.presets[scene.ID]; exists {
		if peer.presetHashes[scene.ID] == hash {
			return nil
		}
		return fmt.Errorf("private scenario identity is immutable")
	}
	prepared, profile, err := s.prepareSceneLocked(scene)
	if err != nil {
		return err
	}
	peer.presets[scene.ID] = preparedScene{prepared, profile, input.SchemaHash}
	peer.presetHashes[scene.ID] = hash
	return nil
}
func (s *Service) ActivateSession(input SessionIdentity, scenario string) (ActivationReceipt, error) {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	peer, err := s.activeSessionLocked(input)
	if err != nil {
		return ActivationReceipt{}, err
	}
	preset, exists := peer.presets[scenario]
	if !exists {
		return ActivationReceipt{}, fmt.Errorf("unknown private scenario")
	}
	return s.activateClientLocked(input.Client, preset.scene, preset.profile), nil
}
func (s *Service) SwitchSession(input SessionIdentity, changes []RuleSwitch) error {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, err := s.activeSessionLocked(input); err != nil {
		return err
	}
	return s.setRulesEnabledLocked(changes, input.Client)
}
func (s *Service) ReleaseSession(input SessionIdentity) (SessionReceipt, error) {
	if err := validSessionIdentity(input); err != nil {
		return SessionReceipt{}, err
	}
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	s.mu.Lock()
	peer, err := s.sessionLocked(input)
	if err != nil {
		s.mu.Unlock()
		if s.evidence == nil {
			return SessionReceipt{}, err
		}
		var proof struct {
			Receipt   SessionReceipt `json:"receipt"`
			TokenHash string         `json:"tokenHash"`
		}
		err = s.evidence.db.View(func(tx *bolt.Tx) error {
			raw := tx.Bucket([]byte("control")).Get([]byte("session/" + input.ID))
			if raw == nil {
				return fmt.Errorf("no release proof")
			}
			return json.Unmarshal(raw, &proof)
		})
		if err != nil || proof.Receipt.State != "released" || proof.Receipt.Owner != input.Owner || proof.Receipt.Client != input.Client || proof.Receipt.SchemaHash != input.SchemaHash || subtle.ConstantTimeCompare([]byte(proof.TokenHash), []byte(sessionHash(input.Token))) != 1 {
			return SessionReceipt{}, fmt.Errorf("authenticated release proof is unavailable")
		}
		return proof.Receipt, nil
	}
	s.mu.Unlock()
	if err := closeSessionRead(peer); err != nil {
		return SessionReceipt{}, err
	}
	s.mu.Lock()
	if peer.receipt.State != "released" {
		if peer.originalScene == nil {
			delete(s.clientScenes, input.Client)
			delete(s.clientProfiles, input.Client)
		} else {
			s.clientScenes[input.Client] = *peer.originalScene
			s.clientProfiles[input.Client] = peer.originalProfile
		}
		if peer.originalScenario == "" {
			delete(s.clientScenarios, input.Client)
		} else {
			s.clientScenarios[input.Client] = peer.originalScenario
		}
		s.resetClientWindow(input.Client)
		s.configurationRevision++
		raw, _ := json.Marshal(struct {
			Scene    *Scene
			Scenario string
		}{peer.originalScene, peer.originalScenario})
		peer.receipt.State = "released"
		peer.receipt.ConfigurationRevision = s.configurationRevision
		peer.receipt.RestoredHash = sessionHash(string(raw))
	}
	s.mu.Unlock()
	// Retain the ownership gate until the durable release proof is committed.
	if err = s.saveSession(peer); err != nil {
		return SessionReceipt{}, err
	}
	s.mu.Lock()
	delete(s.peerSessions, input.Client)
	s.mu.Unlock()
	return peer.receipt, nil
}

func closeSessionRead(peer *PeerSession) error {
	if peer.read != nil {
		if err := peer.read.close(); err != nil {
			return err
		}
		peer.read = nil
	}
	if peer.readTimeout != nil {
		peer.readTimeout.Stop()
		peer.readTimeout = nil
	}
	return nil
}
func (s *Service) EndSessionRead(input SessionIdentity, readID string) error {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	s.mu.Lock()
	peer, err := s.sessionLocked(input)
	s.mu.Unlock()
	if err != nil {
		return err
	}
	if peer.readId == readID {
		return closeSessionRead(peer)
	}
	return nil
}
func (s *Service) SessionSnapshot(input SessionIdentity, full bool, offset, limit int, readID string) (map[string]any, error) {
	s.sessionsMu.Lock()
	defer s.sessionsMu.Unlock()
	s.mu.Lock()
	peer, err := s.activeSessionLocked(input)
	if err != nil {
		s.mu.Unlock()
		return nil, err
	}
	if offset < 0 || limit < 1 || limit > 200 {
		s.mu.Unlock()
		return nil, fmt.Errorf("invalid evidence page")
	}
	if s.evidence == nil {
		s.mu.Unlock()
		return nil, fmt.Errorf("immutable session evidence requires durable indexed storage")
	}

	if offset == 0 {
		if peer.read != nil {
			s.mu.Unlock()
			return nil, fmt.Errorf("a previous evidence read remains owned")
		}
		generation, scope := s.generation, s.clientGenerations[input.Client]
		scene := s.sceneForClient(input.Client)
		failures, dropped := s.interceptionSnapshotForClient(input.Client)
		archiveError := s.archiveErrorsByClient[input.Client]
		scopes := map[string]uint64{}
		known := map[string]bool{}
		for key, value := range s.clientGenerations {
			scopes[key] = value
		}
		for key, value := range s.knownClients {
			known[key] = value
		}
		watermark := s.evidence.watermark()
		s.mu.Unlock()
		s.evidence.barrier(watermark)
		view, err := s.evidence.beginRead(generation, scope, input.Client, scopes, known)
		if err != nil {
			return nil, err
		}
		unassigned := view.unassigned
		if failure := s.evidence.windowFailure(generation, scopes, known, input.Client); failure != "" {
			archiveError = failure
		}
		peer.read = view
		peer.readId = randomID()
		peer.readMetadata = map[string]any{"sessionId": input.ID, "snapshotId": peer.readId, "clientAddress": input.Client, "scenarioId": scene.ID, "captureGeneration": generation, "scopeGeneration": scope, "flows": []Flow{}, "inflight": view.inflight, "droppedFlows": unassigned, "unattributedFlows": unassigned, "archiveError": archiveError, "observedRequestsComplete": archiveError == "" && dropped == 0 && unassigned == 0, "interceptionFailures": failures, "droppedInterceptionFailures": dropped, "ruleEndpoints": ruleEndpoints(scene), "totalFlows": view.total, "evidenceRevision": watermark}
		peer.readTimeout = time.AfterFunc(20*time.Second, func() { s.sessionsMu.Lock(); defer s.sessionsMu.Unlock(); closeSessionRead(peer) })
	} else {
		s.mu.Unlock()
		if peer.read == nil || readID != peer.readId {
			return nil, fmt.Errorf("evidence snapshot identity expired or differs")
		}
	}
	if offset > peer.read.total {
		return nil, fmt.Errorf("invalid evidence offset")
	}
	flows, err := peer.read.page(offset, limit, full)
	if err != nil {
		return nil, err
	}
	value := map[string]any{}
	for key, entry := range peer.readMetadata {
		value[key] = entry
	}
	value["flows"] = flows
	end := offset + len(flows)
	value["nextOffset"] = end
	value["pageComplete"] = end == peer.read.total
	if end == peer.read.total {
		if err = closeSessionRead(peer); err != nil {
			return nil, err
		}
	}
	return value, nil
}

func (s *Service) Status(client string) map[string]any {
	s.mu.Lock()
	defer s.mu.Unlock()
	hash := ""
	if s.Registry != nil {
		hash = s.Registry.Hash
	}
	scene := s.sceneForClient(client)
	state := "idle"
	session := ""
	if peer := s.peerSessions[client]; peer != nil {
		state = peer.receipt.State
		session = peer.identity.ID
	}
	return map[string]any{"schemaHash": hash, "captureGeneration": s.generation, "scopeGeneration": s.clientGenerations[client], "configurationRevision": s.configurationRevision, "scenarioId": scene.ID, "rules": ruleEndpoints(scene), "sessionId": session, "sessionState": state, "activeSessions": len(s.peerSessions)}
}
