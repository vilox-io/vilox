package netplane

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/andybalholm/brotli"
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

func contentReader(body []byte, encoding string) (io.ReadCloser, error) {
	var reader io.ReadCloser
	var err error
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return io.NopCloser(bytes.NewReader(body)), nil
	case "gzip":
		reader, err = gzip.NewReader(bytes.NewReader(body))
	case "deflate":
		reader, err = zlib.NewReader(bytes.NewReader(body))
		if err != nil {
			reader = flate.NewReader(bytes.NewReader(body))
			err = nil
		}
	case "br":
		reader = io.NopCloser(brotli.NewReader(bytes.NewReader(body)))
	default:
		return nil, errors.New("HTTP_CONTENT_ENCODING_UNSUPPORTED")
	}
	return reader, err
}
