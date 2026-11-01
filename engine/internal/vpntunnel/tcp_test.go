package vpntunnel

import (
	"bufio"
	"strings"
	"testing"
)

func TestProtocolPrefixRequiresObservedHTTPMethod(t *testing.T) {
	for _, raw := range []string{"GET / HTTP/1.1\r\n", "PATCH / HTTP/1.1\r\n", "PRI * HTTP/2.0\r\n"} {
		if !isHTTPPrefix(bufio.NewReader(strings.NewReader(raw))) {
			t.Fatal(raw)
		}
	}
	for _, raw := range []string{"SSH-2.0-OpenSSH\r\n", "POSTGRES_BINARY", "M-SEARCH / HTTP/1.1\r\n", "\x00opaque"} {
		if isHTTPPrefix(bufio.NewReader(strings.NewReader(raw))) {
			t.Fatal(raw)
		}
	}
}
