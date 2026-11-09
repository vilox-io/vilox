package netplane

import (
	"errors"
	"io"

	"dev.vilox/engine/internal/contracts"
)

// DecodeHTTPContent applies the capture plane's HTTP content encodings and body
// limit to complete original evidence outside a live capture's memory scope.
func DecodeHTTPContent(body []byte, encoding string) ([]byte, error) {
	reader, err := contentReader(body, encoding)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	decoded, err := io.ReadAll(io.LimitReader(reader, contracts.MaxCapturedBodyBytes+1))
	if err != nil {
		return nil, err
	}
	if len(decoded) > contracts.MaxCapturedBodyBytes {
		return nil, errors.New("HTTP_CONTENT_DECODE_TOO_LARGE")
	}
	return decoded, nil
}
