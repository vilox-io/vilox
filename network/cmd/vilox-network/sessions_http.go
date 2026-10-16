package main

import (
	"encoding/json"
	"io"
	"net/http"

	network "vilox.local/network"
)

func registerSessions(mux *http.ServeMux, s *network.Service, workerID string) {
	for _, operation := range []string{"acquire", "prepare", "activate", "rules", "release", "snapshot", "snapshot/end"} {
		mux.HandleFunc("POST /sessions/"+operation, func(w http.ResponseWriter, r *http.Request) {
			write := func(code int, value any) {
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(code)
				json.NewEncoder(w).Encode(value)
			}
			var input struct {
				network.SessionIdentity
				WorkerID   string               `json:"workerId"`
				Scene      network.Scene        `json:"scene"`
				ScenarioID string               `json:"scenarioId"`
				Rules      []network.RuleSwitch `json:"rules"`
				Full       bool                 `json:"full"`
				Offset     int                  `json:"offset"`
				Limit      int                  `json:"limit"`
				SnapshotID string               `json:"snapshotId"`
			}
			decoder := json.NewDecoder(io.LimitReader(r.Body, 16<<20))
			decoder.DisallowUnknownFields()
			if err := decoder.Decode(&input); err != nil || input.WorkerID != workerID {
				write(400, map[string]string{"error": "invalid session request or proxy service identity"})
				return
			}
			var value any
			var err error
			switch operation {
			case "acquire":
				value, err = s.AcquireSession(input.SessionIdentity)
			case "prepare":
				err = s.PrepareSession(input.SessionIdentity, input.Scene)
				value = map[string]string{"scenarioId": input.Scene.ID}
			case "activate":
				value, err = s.ActivateSession(input.SessionIdentity, input.ScenarioID)
			case "rules":
				err = s.SwitchSession(input.SessionIdentity, input.Rules)
				value = map[string]string{"sessionId": input.ID}
			case "release":
				value, err = s.ReleaseSession(input.SessionIdentity)
			case "snapshot/end":
				err = s.EndSessionRead(input.SessionIdentity, input.SnapshotID)
				value = map[string]bool{"closed": true}
			case "snapshot":
				value, err = s.SessionSnapshot(input.SessionIdentity, input.Full, input.Offset, input.Limit, input.SnapshotID)
			}
			if err != nil {
				write(409, map[string]string{"error": err.Error()})
				return
			}
			write(200, value)
		})
	}
}
