package netplane

import (
	"bytes"
	"compress/flate"
	"compress/gzip"
	"compress/zlib"
	"errors"
	"io"
	"strings"

	"github.com/andybalholm/brotli"
)

const maxCapturedBody = 32 << 20

func DecodeHTTPContent(body []byte, encoding string) ([]byte, error) {
	reader, err := contentReader(body, encoding)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	decoded, err := io.ReadAll(io.LimitReader(reader, maxCapturedBody+1))
	if err != nil {
		return nil, err
	}
	if len(decoded) > maxCapturedBody {
		return nil, errors.New("HTTP_CONTENT_DECODE_TOO_LARGE")
	}
	return decoded, nil
}

func contentReader(b []byte, encoding string) (io.ReadCloser, error) {
	var reader io.ReadCloser
	var err error
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "identity":
		return io.NopCloser(bytes.NewReader(b)), nil
	case "gzip":
		reader, err = gzip.NewReader(bytes.NewReader(b))
	case "deflate":
		reader, err = zlib.NewReader(bytes.NewReader(b))
		if err != nil {
			reader = flate.NewReader(bytes.NewReader(b))
			err = nil
		}
	case "br":
		reader = io.NopCloser(brotli.NewReader(bytes.NewReader(b)))
	default:
		return nil, errors.New("unsupported content encoding for rewrite")
	}
	if err != nil {
		return nil, err
	}
	return reader, nil
}
