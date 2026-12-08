package netplane

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/klauspost/compress/zstd"
)

// GRPCMessage is one decoded length-prefixed message. Compressed preserves the
// frame's own flag; a stream may mix compressed and uncompressed messages.
type GRPCMessage struct {
	Compressed bool
	Body       []byte
}

var errGRPCSize = errors.New("GRPC_BODY_BUDGET_EXCEEDED")

// ErrGRPCCompression lets protocol adapters report their own public error code
// without parsing the unsupported encoding's diagnostic text.
var ErrGRPCCompression = errors.New("GRPC_COMPRESSION_UNSUPPORTED")

func grpcFrameHeader(header []byte) (length uint32, compressed bool, err error) {
	if header[0] > 1 {
		return 0, false, errors.New("invalid gRPC compression flag")
	}
	return binary.BigEndian.Uint32(header[1:5]), header[0] == 1, nil
}

// GRPCReader reads explicitly framed messages without waiting for stream EOF.
// Its wire and decoded budgets apply to the entire stream. The caller owns the
// source's cancellation and close; Next never adds a deadline or retries it.
type GRPCReader struct {
	source   io.Reader
	encoding string
	wire     int
	decoded  int
	err      error
}

func NewGRPCReader(source io.Reader, encoding string) *GRPCReader {
	return &GRPCReader{source: source, encoding: encoding}
}

// Next returns io.EOF only at a frame boundary. Any malformed or interrupted
// frame is terminal: subsequent calls return the same error without consuming
// more bytes or interpreting the remainder as an unframed message.
func (r *GRPCReader) Next() (GRPCMessage, error) {
	if r.err != nil {
		return GRPCMessage{}, r.err
	}
	message, err := r.next()
	if err != nil {
		r.err = err
	}
	return message, err
}

func (r *GRPCReader) next() (GRPCMessage, error) {
	var header [5]byte
	read, err := io.ReadFull(r.source, header[:])
	if err != nil {
		if err == io.EOF && read == 0 {
			return GRPCMessage{}, io.EOF
		}
		return GRPCMessage{}, fmt.Errorf("truncated gRPC frame header: %w", err)
	}
	length, compressed, err := grpcFrameHeader(header[:])
	if err != nil {
		return GRPCMessage{}, err
	}
	if uint64(length)+5 > uint64(contracts.MaxCapturedBodyBytes-r.wire) {
		return GRPCMessage{}, errGRPCSize
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(r.source, payload); err != nil {
		return GRPCMessage{}, fmt.Errorf("truncated gRPC frame payload: %w", err)
	}
	r.wire += 5 + len(payload)
	body, err := decodeGRPCMessage(payload, compressed, r.encoding, contracts.MaxCapturedBodyBytes-r.decoded)
	if err != nil {
		return GRPCMessage{}, err
	}
	r.decoded += len(body)
	return GRPCMessage{Compressed: compressed, Body: body}, nil
}

func splitGRPCFrame(raw []byte) (payload, remaining []byte, compressed bool, err error) {
	if len(raw) < 5 {
		return nil, nil, false, errors.New("truncated gRPC frame")
	}
	length, compressed, err := grpcFrameHeader(raw[:5])
	if err != nil {
		return nil, nil, false, err
	}
	if uint64(length) > uint64(len(raw)-5) {
		return nil, nil, false, errors.New("truncated gRPC frame payload")
	}
	end := 5 + int(length)
	return raw[5:end], raw[end:], compressed, nil
}

type grpcDecompressor struct {
	io.ReadCloser
	source *bytes.Reader
}

func (r *grpcDecompressor) Read(body []byte) (int, error) {
	n, err := r.ReadCloser.Read(body)
	if err == io.EOF && r.source.Len() != 0 {
		return n, errors.New("trailing gRPC compressed payload")
	}
	return n, err
}

func grpcCompressionReader(raw []byte, encoding string) (io.ReadCloser, error) {
	source := bytes.NewReader(raw)
	var reader io.ReadCloser
	var err error
	switch encoding {
	case "gzip":
		reader, err = gzip.NewReader(source)
	case "deflate":
		reader, err = zlib.NewReader(source)
	case "zstd":
		var decoder *zstd.Decoder
		decoder, err = zstd.NewReader(source, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(contracts.MaxCapturedBodyBytes))
		if err == nil {
			reader = decoder.IOReadCloser()
		}
	default:
		return nil, fmt.Errorf("%w: %s", ErrGRPCCompression, encoding)
	}
	if err != nil {
		return nil, err
	}
	return &grpcDecompressor{ReadCloser: reader, source: source}, nil
}

func grpcCompressionWriter(out io.Writer, encoding string) (io.WriteCloser, error) {
	switch encoding {
	case "gzip":
		return gzip.NewWriter(out), nil
	case "deflate":
		return zlib.NewWriter(out), nil
	case "zstd":
		return zstd.NewWriter(out, zstd.WithEncoderConcurrency(1))
	default:
		return nil, fmt.Errorf("%w: %s", ErrGRPCCompression, encoding)
	}
}

func decodeGRPCMessage(payload []byte, compressed bool, encoding string, limit int) ([]byte, error) {
	if !compressed {
		if len(payload) > limit {
			return nil, errGRPCSize
		}
		return payload, nil
	}
	reader, err := grpcCompressionReader(payload, encoding)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(reader, int64(limit)+1))
	closeErr := reader.Close()
	if len(body) > limit {
		return nil, errGRPCSize
	}
	if err := errors.Join(readErr, closeErr); err != nil {
		return nil, err
	}
	return body, nil
}

// DecodeGRPC accepts only explicitly framed gRPC bytes, including a zero-frame
// body. Wire and aggregate decoded bodies share the capture body's 32 MiB limit.
// Uncompressed bodies alias raw; compressed bodies are newly allocated.
func DecodeGRPC(raw []byte, encoding string) ([]GRPCMessage, error) {
	if len(raw) > contracts.MaxCapturedBodyBytes {
		return nil, errGRPCSize
	}
	messages := []GRPCMessage{}
	decoded := 0
	for len(raw) > 0 {
		payload, remaining, compressed, err := splitGRPCFrame(raw)
		if err != nil {
			return nil, err
		}
		body, err := decodeGRPCMessage(payload, compressed, encoding, contracts.MaxCapturedBodyBytes-decoded)
		if err != nil {
			return nil, err
		}
		messages = append(messages, GRPCMessage{Compressed: compressed, Body: body})
		decoded += len(body)
		raw = remaining
	}
	return messages, nil
}

type grpcWireBuffer struct{ bytes.Buffer }

func (buffer *grpcWireBuffer) Write(body []byte) (int, error) {
	if len(body) > contracts.MaxCapturedBodyBytes-buffer.Len() {
		return 0, errGRPCSize
	}
	return buffer.Buffer.Write(body)
}

// EncodeGRPC preserves every message's explicit compression flag. Compression
// requires gzip, zlib-wrapped deflate or zstd; no framing is inferred.
func EncodeGRPC(messages []GRPCMessage, encoding string) ([]byte, error) {
	var out grpcWireBuffer
	decoded := 0
	for _, message := range messages {
		if len(message.Body) > contracts.MaxCapturedBodyBytes-decoded {
			return nil, errGRPCSize
		}
		decoded += len(message.Body)
		start := out.Len()
		if _, err := out.Write([]byte{0, 0, 0, 0, 0}); err != nil {
			return nil, err
		}
		if message.Compressed {
			writer, err := grpcCompressionWriter(&out, encoding)
			if err != nil {
				return nil, err
			}
			_, writeErr := writer.Write(message.Body)
			if err := errors.Join(writeErr, writer.Close()); err != nil {
				return nil, err
			}
			out.Bytes()[start] = 1
		} else if _, err := out.Write(message.Body); err != nil {
			return nil, err
		}
		binary.BigEndian.PutUint32(out.Bytes()[start+1:start+5], uint32(out.Len()-start-5))
	}
	return out.Bytes(), nil
}

func DecodeUnary(raw []byte, encoding string) ([]byte, error) {
	if len(raw) > contracts.MaxCapturedBodyBytes {
		return nil, errGRPCSize
	}
	payload, remaining, compressed, err := splitGRPCFrame(raw)
	if err != nil {
		return nil, err
	}
	if len(remaining) != 0 {
		return nil, errors.New("streaming/multiple gRPC frames cannot be rewritten as unary")
	}
	return decodeGRPCMessage(payload, compressed, encoding, contracts.MaxCapturedBodyBytes)
}
