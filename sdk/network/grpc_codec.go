package network

import (
	"bytes"
	"compress/gzip"
	"compress/zlib"
	"encoding/binary"
	"errors"
	"fmt"
	"io"

	"github.com/klauspost/compress/zstd"
	"github.com/vilox-io/vilox/sdk/types"
)

// GRPCMessage is one decoded length-prefixed message. Compressed preserves the
// frame's own flag; a stream may mix compressed and uncompressed messages.
type GRPCMessage struct {
	Compressed bool
	Body       []byte
}

// ErrGRPCFrameTruncated marks a frame whose fixed header or declared payload
// is incomplete.
var ErrGRPCFrameTruncated = errors.New("truncated gRPC frame")

// ErrGRPCCompressionFlagInvalid marks a frame whose compression flag is not 0
// or 1.
var ErrGRPCCompressionFlagInvalid = errors.New("invalid gRPC compression flag")

// ErrGRPCSize marks wire or decoded data that exceeds the active size budget.
var ErrGRPCSize = errors.New("GRPC_BODY_BUDGET_EXCEEDED")

// ErrGRPCCompression lets protocol adapters report their own public error code
// without parsing the unsupported encoding's diagnostic text.
var ErrGRPCCompression = errors.New("GRPC_COMPRESSION_UNSUPPORTED")

func grpcFrameHeader(header []byte) (length uint32, compressed bool, err error) {
	if header[0] > 1 {
		return 0, false, ErrGRPCCompressionFlagInvalid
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
	if uint64(length)+5 > uint64(types.MaxCapturedBodyBytes-r.wire) {
		return GRPCMessage{}, ErrGRPCSize
	}
	payload := make([]byte, int(length))
	if _, err := io.ReadFull(r.source, payload); err != nil {
		return GRPCMessage{}, fmt.Errorf("truncated gRPC frame payload: %w", err)
	}
	r.wire += 5 + len(payload)
	body, err := decodeGRPCPayload(payload, compressed, r.encoding, types.MaxCapturedBodyBytes-r.decoded, types.MaxCapturedBodyBytes)
	if err != nil {
		return GRPCMessage{}, err
	}
	r.decoded += len(body)
	return GRPCMessage{Compressed: compressed, Body: body}, nil
}

// SplitGRPCFrame splits one explicit 5-byte length-prefixed gRPC frame from raw.
func SplitGRPCFrame(raw []byte) (payload, remaining []byte, compressed bool, err error) {
	if len(raw) < 5 {
		return nil, nil, false, ErrGRPCFrameTruncated
	}
	length, compressed, err := grpcFrameHeader(raw[:5])
	if err != nil {
		return nil, nil, false, err
	}
	if uint64(length) > uint64(len(raw)-5) {
		return nil, nil, false, fmt.Errorf("%w payload", ErrGRPCFrameTruncated)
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

func grpcCompressionReader(raw []byte, encoding string, maxMemory int) (io.ReadCloser, error) {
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
		decoder, err = zstd.NewReader(source, zstd.WithDecoderConcurrency(1), zstd.WithDecoderMaxMemory(uint64(max(maxMemory, 1))))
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

// DecodeGRPCPayload decodes one frame payload within limit bytes. Uncompressed
// bodies alias payload; compressed bodies are newly allocated. limit also caps
// zstd decoder memory, and exceeding it returns ErrGRPCSize.
func DecodeGRPCPayload(payload []byte, compressed bool, encoding string, limit int) ([]byte, error) {
	return decodeGRPCPayload(payload, compressed, encoding, limit, limit)
}

func decodeGRPCPayload(payload []byte, compressed bool, encoding string, decodedLimit, maxMemory int) ([]byte, error) {
	if decodedLimit < 0 {
		return nil, ErrGRPCSize
	}
	if !compressed {
		if len(payload) > decodedLimit {
			return nil, ErrGRPCSize
		}
		return payload, nil
	}
	reader, err := grpcCompressionReader(payload, encoding, maxMemory)
	if err != nil {
		return nil, err
	}
	body, readErr := io.ReadAll(io.LimitReader(reader, int64(decodedLimit)+1))
	closeErr := reader.Close()
	if len(body) > decodedLimit {
		return nil, ErrGRPCSize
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
	if len(raw) > types.MaxCapturedBodyBytes {
		return nil, ErrGRPCSize
	}
	messages := []GRPCMessage{}
	decoded := 0
	for len(raw) > 0 {
		payload, remaining, compressed, err := SplitGRPCFrame(raw)
		if err != nil {
			return nil, err
		}
		body, err := decodeGRPCPayload(payload, compressed, encoding, types.MaxCapturedBodyBytes-decoded, types.MaxCapturedBodyBytes)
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
	if len(body) > types.MaxCapturedBodyBytes-buffer.Len() {
		return 0, ErrGRPCSize
	}
	return buffer.Buffer.Write(body)
}

// EncodeGRPC preserves every message's explicit compression flag. Compression
// requires gzip, zlib-wrapped deflate or zstd; no framing is inferred.
func EncodeGRPC(messages []GRPCMessage, encoding string) ([]byte, error) {
	var out grpcWireBuffer
	decoded := 0
	for _, message := range messages {
		if len(message.Body) > types.MaxCapturedBodyBytes-decoded {
			return nil, ErrGRPCSize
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
	if len(raw) > types.MaxCapturedBodyBytes {
		return nil, ErrGRPCSize
	}
	payload, remaining, compressed, err := SplitGRPCFrame(raw)
	if err != nil {
		return nil, err
	}
	if len(remaining) != 0 {
		return nil, errors.New("streaming/multiple gRPC frames cannot be rewritten as unary")
	}
	return decodeGRPCPayload(payload, compressed, encoding, types.MaxCapturedBodyBytes, types.MaxCapturedBodyBytes)
}
