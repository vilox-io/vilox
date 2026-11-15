package model

import (
	"errors"
	"strings"

	"golang.org/x/net/http/httpguts"
)

func validateHeaders(headers map[string]string) error {
	seen := make(map[string]bool, len(headers))
	for name, value := range headers {
		if !httpguts.ValidHeaderFieldName(name) || !httpguts.ValidHeaderFieldValue(value) {
			return errors.New("MODEL_HEADER_INVALID")
		}
		lower := strings.ToLower(name)
		if seen[lower] {
			return errors.New("MODEL_HEADER_DUPLICATE")
		}
		seen[lower] = true
		// Authentication, encoding and transport framing belong to the request
		// builder and HTTP transport, not to connection-specific metadata.
		switch lower {
		case "authorization", "content-type", "host", "content-length", "connection", "transfer-encoding", "trailer", "te", "upgrade", "proxy-connection", "keep-alive":
			return errors.New("MODEL_HEADER_RESERVED")
		}
	}
	return nil
}
