package network

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/vilox-io/vilox/sdk/types"
)

// DecodeHTTPContent applies the capture plane's HTTP content encodings and body
// limit to complete original evidence outside a live capture's memory scope.
func DecodeHTTPContent(body []byte, encoding string) ([]byte, error) {
	codings, err := parseHTTPContentEncoding(encoding)
	if err != nil {
		return nil, err
	}
	decoded := body
	if len(codings) == 0 {
		return decodeHTTPStage(decoded, "identity")
	}
	for i := len(codings) - 1; i >= 0; i-- {
		decoded, err = decodeHTTPStage(decoded, codings[i])
		if err != nil {
			return nil, err
		}
	}
	return decoded, nil
}

func parseHTTPContentEncoding(encoding string) ([]string, error) {
	encoding = strings.Trim(encoding, " \t")
	if encoding == "" {
		return nil, nil
	}
	parts := strings.Split(encoding, ",")
	codings := make([]string, 0, len(parts))
	for _, part := range parts {
		coding := strings.ToLower(strings.Trim(part, " \t"))
		switch coding {
		case "identity", "gzip", "deflate", "br":
			codings = append(codings, coding)
		default:
			return nil, errors.New("HTTP_CONTENT_ENCODING_UNSUPPORTED")
		}
	}
	return codings, nil
}

func decodeHTTPStage(body []byte, coding string) ([]byte, error) {
	var reader io.ReadCloser
	var err error
	switch coding {
	case "identity":
		if len(body) > types.MaxCapturedBodyBytes {
			return nil, errors.New("HTTP_CONTENT_DECODE_TOO_LARGE")
		}
		return bytes.Clone(body), nil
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
	if err != nil {
		return nil, err
	}
	decoded, readErr := io.ReadAll(io.LimitReader(reader, types.MaxCapturedBodyBytes+1))
	closeErr := reader.Close()
	if readErr != nil {
		return nil, readErr
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if len(decoded) > types.MaxCapturedBodyBytes {
		return nil, errors.New("HTTP_CONTENT_DECODE_TOO_LARGE")
	}
	return decoded, nil
}
