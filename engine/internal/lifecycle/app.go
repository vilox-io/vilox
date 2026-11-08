package lifecycle

// AppRetirement binds one final termination to the run's frozen App and exact
// device holder. WebInputs retain their original interrupted outcomes; ending
// the App establishes a fresh execution boundary, not their past effects.
type AppRetirement struct {
	WorkspaceID    string   `json:"workspaceId"`
	RunID          string   `json:"runId"`
	DeviceID       string   `json:"deviceId"`
	HoldID         string   `json:"holdId"`
	DefinitionHash string   `json:"definitionHash"`
	AppID          string   `json:"appId"`
	InputID        string   `json:"inputId"`
	WebInputs      []string `json:"webInputs"`
	SourceClients  []string `json:"sourceClients,omitempty"`
}

func AppRetirementResourceID(hold string) string { return hold + ":app_execution" }
