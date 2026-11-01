package netplane

import (
	"bytes"
	"compress/flate"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"reflect"
	"strings"
	"testing"
)

func TestGRPCCodecPreservesMixedFrameCompressionAndUnaryCardinality(t *testing.T) {
	for _, encoding := range []string{"gzip", "deflate", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			messages := []GRPCMessage{{Body: []byte("first")}, {Compressed: true, Body: []byte("second")}, {Body: []byte{}}, {Compressed: true, Body: []byte{}}}
			wire, err := EncodeGRPC(messages, encoding)
			if err != nil {
				t.Fatal(err)
			}
			decoded, err := DecodeGRPC(wire, encoding)
			if err != nil || !reflect.DeepEqual(decoded, messages) {
				t.Fatal("stream messages or compression flags changed", decoded, err)
			}
			if _, err := DecodeUnary(wire, encoding); err == nil {
				t.Fatal("unary decoding accepted a multi-message stream")
			}
			for _, message := range messages {
				wire, err := EncodeGRPC([]GRPCMessage{message}, encoding)
				if err != nil {
					t.Fatal(err)
				}
				body, err := DecodeUnary(wire, encoding)
				if err != nil || !bytes.Equal(body, message.Body) {
					t.Fatal("single stream message did not decode as unary", body, err)
				}
			}
		})
	}
	decoded, err := DecodeGRPC(nil, "identity")
	if err != nil || len(decoded) != 0 {
		t.Fatal("zero-message stream was rejected", decoded, err)
	}
	if _, err := DecodeUnary(nil, "identity"); err == nil {
		t.Fatal("zero-message stream was accepted as unary")
	}
}

func TestGRPCCodecRejectsMalformedFramesWithoutRawPayloadFallback(t *testing.T) {
	for name, wire := range map[string][]byte{
		"raw protobuf":        {0x0a, 0x03, 'r', 'p', 'c'},
		"short header":        {0, 0, 0, 0},
		"oversized length":    {0, 255, 255, 255, 255},
		"incomplete payload":  {0, 0, 0, 0, 2, 1},
		"invalid flag":        {2, 0, 0, 0, 0},
		"grpc web trailer":    {128, 0, 0, 0, 0},
		"trailing byte":       {0, 0, 0, 0, 0, 0},
		"invalid compression": {1, 0, 0, 0, 2, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			if messages, err := DecodeGRPC(wire, "gzip"); err == nil || messages != nil {
				t.Fatal("malformed wire was accepted or partially returned", messages, err)
			}
		})
	}
	for _, encoding := range []string{"", "identity", "snappy"} {
		if _, err := EncodeGRPC([]GRPCMessage{{Compressed: true, Body: []byte("body")}}, encoding); !errors.Is(err, ErrGRPCCompression) {
			t.Fatal("unsupported compression was accepted", encoding, err)
		}
		if _, err := DecodeGRPC([]byte{1, 0, 0, 0, 0}, encoding); !errors.Is(err, ErrGRPCCompression) {
			t.Fatal("unsupported compressed frame was decoded", encoding, err)
		}
	}
}

func TestGRPCDeflateRequiresZlibContainerAndCompletePayload(t *testing.T) {
	var compressed bytes.Buffer
	writer, err := flate.NewWriter(&compressed, flate.DefaultCompression)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := writer.Write([]byte("raw deflate")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	wire := append([]byte{1, 0, 0, 0, 0}, compressed.Bytes()...)
	binary.BigEndian.PutUint32(wire[1:5], uint32(compressed.Len()))
	if _, err := DecodeGRPC(wire, "deflate"); err == nil {
		t.Fatal("raw deflate was silently accepted as zlib-wrapped deflate")
	}
	wire, err = EncodeUnary([]byte("zlib container"), "deflate")
	if err != nil {
		t.Fatal(err)
	}
	wire = append(wire, 1)
	binary.BigEndian.PutUint32(wire[1:5], uint32(len(wire)-5))
	if _, err := DecodeGRPC(wire, "deflate"); err == nil {
		t.Fatal("compressed payload with trailing data was accepted")
	}
}

func TestGRPCZstdDecodesSpecifiedRawBlockAndRejectsBrokenFrames(t *testing.T) {
	// RFC 8878: single-segment frame, content size 5, last raw block of 5.
	payload, err := hex.DecodeString("28b52ffd200529000068656c6c6f")
	if err != nil {
		t.Fatal(err)
	}
	wire := append([]byte{1, 0, 0, 0, byte(len(payload))}, payload...)
	body, err := DecodeUnary(wire, "zstd")
	if err != nil || string(body) != "hello" {
		t.Fatal(string(body), err)
	}
	for _, malformed := range [][]byte{payload[:len(payload)-1], append(append([]byte{}, payload...), 1)} {
		wire := append([]byte{1, 0, 0, 0, byte(len(malformed))}, malformed...)
		if _, err := DecodeGRPC(wire, "zstd"); err == nil {
			t.Fatal("malformed zstd payload was accepted")
		}
	}
}

func TestGRPCCodecBoundsAggregateDecodedMessages(t *testing.T) {
	message := []byte(strings.Repeat("x", maxCapturedBody/2+1))
	wire, err := EncodeUnary(message, "gzip")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeGRPC(append(wire, wire...), "gzip"); !errors.Is(err, errGRPCSize) {
		t.Fatal("aggregate decompressed bodies exceeded the capture budget", err)
	}
	if _, err := EncodeGRPC([]GRPCMessage{{Compressed: true, Body: message}, {Compressed: true, Body: message}}, "gzip"); !errors.Is(err, errGRPCSize) {
		t.Fatal("encoding accepted aggregate decoded bodies over the budget", err)
	}
}

func TestRewriteScopeUsesTheSameDeflateCodec(t *testing.T) {
	scope := &rewriteScope{pool: newCaptureMemory(64<<20, 64<<20), workspace: "w"}
	defer scope.close()
	wire, err := scope.encodeUnary([]byte("fixture"), "deflate")
	if err != nil {
		t.Fatal(err)
	}
	body, err := DecodeUnary(wire, "deflate")
	if err != nil || string(body) != "fixture" {
		t.Fatal("rewrite encoding did not follow the shared codec", body, err)
	}
	decoded, err := scope.decodeUnary(t.Context(), wire, "deflate")
	if err != nil || string(decoded) != "fixture" {
		t.Fatal("rewrite decoding did not follow the shared codec", decoded, err)
	}
	if _, err := scope.decodeUnary(t.Context(), append(wire, wire...), "deflate"); err == nil {
		t.Fatal("unary rewriting accepted multiple frames")
	}
}
