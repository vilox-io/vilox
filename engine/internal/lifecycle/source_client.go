package lifecycle

// SourceClient is the shared identity of one host-route attempt attachment.
// ClientInputID proves the App was terminated before this source opened;
// RetirementInputID proves the managed client ended after its producers closed.
// The route proves connection ownership only, never an App UID.
type SourceClient struct {
	SourceID           string `json:"sourceId"`
	WorkspaceID        string `json:"workspaceId"`
	SessionID          string `json:"sessionId"`
	DeviceID           string `json:"deviceId"`
	RunID              string `json:"runId"`
	AttemptID          string `json:"attemptId"`
	BindingID          string `json:"bindingId"`
	AppID              string `json:"appId"`
	DefinitionHash     string `json:"definitionHash"`
	ClientGeneration   string `json:"clientGeneration"`
	RouteID            string `json:"routeId"`
	RouteOwnerHash     string `json:"routeOwnerHash"`
	AttachmentID       string `json:"attachmentId"`
	State              string `json:"state"`
	ClientInputID      string `json:"clientInputId,omitempty"`
	ClientProofRef     string `json:"clientProofRef,omitempty"`
	RetirementInputID  string `json:"retirementInputId,omitempty"`
	RetirementStatus   string `json:"retirementStatus"`
	RetirementProofRef string `json:"retirementProofRef,omitempty"`
}
