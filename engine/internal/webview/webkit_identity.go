package webview

// WebKitOwner carries independent native App/process/executable proof. The
// Inspector relay's application label is metadata, not installed bundle proof.
type WebKitOwner struct {
	Native Owner
}
