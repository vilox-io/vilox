package netplane

import "dev.vilox/engine/internal/store"

const (
	requestDomainDirectHTTP        = "direct_http1_h2_modern_tls"
	requestDomainPrefixParser      = "rfc_http_request_prefix_v1"
	requestDomainApplicationHTTP   = "http1_h2_application"
	requestDomainApplicationParser = "rfc_http_application_prefix_v1"
)

func httpMethodFirstOctet(first byte) bool {
	if first >= '0' && first <= '9' || first >= 'A' && first <= 'Z' || first >= 'a' && first <= 'z' {
		return true
	}
	switch first {
	case '!', '#', '$', '%', '&', '\'', '*', '+', '-', '.', '^', '_', '`', '|', '~':
		return true
	}
	return false
}

// The caller proves original client offset-zero provenance at this exact
// layer. Arbitrary chunks, resumed streams and application bytes from another
// protocol cannot establish it. Nil means unknown. An exclusion concerns only
// the declared request grammar, never transport completeness.
func requestDomainExclusionForLayerPrefix(prefix []byte, layer string) *store.NetworkRequestDomainExclusion {
	if layer == transportLayerTLSApplication {
		if len(prefix) == 0 {
			return nil
		}
		first := prefix[0]
		// Leading empty lines and request-line whitespace remain candidates.
		// Other control octets cannot start either HTTP application grammar;
		// at this layer they are not encrypted records or SSL compatibility.
		if first == '\r' || first == '\n' || first == ' ' || first == '\t' || first == '\v' || first == '\f' || httpMethodFirstOctet(first) {
			return nil
		}
		return &store.NetworkRequestDomainExclusion{Domain: requestDomainApplicationHTTP, Parser: requestDomainApplicationParser, Layer: layer}
	}
	if layer != transportLayerTCP {
		return nil
	}
	// A high first bit can belong to the two-octet SSLv2-compatible header;
	// do not decide before its following message type is actually available.
	if len(prefix) < 3 {
		return nil
	}
	first := prefix[0]
	// At original TCP offset zero, NUL is neither an HTTP method/robustness
	// whitespace (RFC 9112 sections 2.2/3) nor a TLS ContentType (RFC 8446
	// appendix B.1 marks zero invalid). An SSLv2-compatible ClientHello needs
	// the first length octet's high bit set (RFC 5246 appendix E.2). Require
	// the complete five-byte record-header prefix; shorter input stays unknown.
	if first == 0 && len(prefix) >= 5 {
		return &store.NetworkRequestDomainExclusion{Domain: requestDomainDirectHTTP, Parser: requestDomainPrefixParser, Layer: layer}
	}
	// RFC 9112 sections 2.2/3 tolerate leading empty lines and whitespace.
	// Keep other control-led prefixes conservative, including every current TLS
	// record ContentType (RFC 8446 sections 5.1/B.1), even if malformed later.
	if first <= ' ' || first == 0x7f {
		return nil
	}
	// HTTP methods are any nonempty token, not a fixed list or uppercase-only.
	// The HTTP/2 client preface also starts with a token (RFC 9113 section 3.4).
	// These are precisely the tchar alternatives from RFC 9110 section 5.6.2.
	if httpMethodFirstOctet(first) {
		return nil
	}
	// RFC 5246 appendix E.2 permits a two-octet, high-bit length header for
	// compatibility ClientHello; its message type MUST be 1. RFC 6176 section 3
	// still allows servers to accept it. Preserve even malformed candidates.
	// Another initial message cannot establish that compatibility handshake.
	if first&0x80 != 0 && prefix[2] == 1 {
		return nil
	}
	return &store.NetworkRequestDomainExclusion{Domain: requestDomainDirectHTTP, Parser: requestDomainPrefixParser, Layer: layer}
}
