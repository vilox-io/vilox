package webview

// WebKitOwner separates the native App identity from the application identity
// advertised by the OS Inspector relay. A simulator executable can declare a
// different application-identifier in its actual Mach-O entitlements. The
// provider proves that value; the browser never derives or strips a prefix.
type WebKitOwner struct {
	Native                Owner
	ApplicationIdentifier string
}
