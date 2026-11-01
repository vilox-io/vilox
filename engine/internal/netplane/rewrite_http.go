package netplane

import (
	"context"
	"encoding/binary"
	"errors"
	"google.golang.org/protobuf/proto"
)

type rewriteWriter struct{ buffer *captureBuffer }

func (w rewriteWriter) Write(data []byte) (int, error) {
	if w.buffer.Len()+len(data) > maxCapturedBody {
		return 0, errRewriteSize
	}
	if !w.buffer.append(data) {
		return 0, errRewriteMemory
	}
	return len(data), nil
}
func (s *rewriteScope) decode(ctx context.Context, raw []byte, encoding string) ([]byte, error) {
	if encoding == "" || encoding == "identity" {
		return raw, nil
	}
	reader, err := contentReader(raw, encoding)
	if err != nil {
		return nil, err
	}
	defer reader.Close()
	decoded, err := s.read(ctx, reader)
	if err != nil {
		return nil, err
	}
	return decoded.buffer.Bytes(), nil
}
func (s *rewriteScope) decodeUnary(ctx context.Context, raw []byte, encoding string) ([]byte, error) {
	if len(raw) < 5 || raw[0] > 1 || uint64(binary.BigEndian.Uint32(raw[1:5])) != uint64(len(raw)-5) {
		return nil, errors.New("UNARY_GRPC_FRAME_REQUIRED")
	}
	if raw[0] == 0 {
		return raw[5:], nil
	}
	reader, err := grpcCompressionReader(raw[5:], encoding)
	if err != nil {
		return nil, err
	}
	decoded, readErr := s.read(ctx, reader)
	if err = errors.Join(readErr, reader.Close()); err != nil {
		return nil, err
	}
	return decoded.buffer.Bytes(), nil
}

func (s *rewriteScope) validateGRPCWire(ctx context.Context, raw []byte, encoding string) error {
	decoded := 0
	for len(raw) > 0 {
		_, remaining, _, err := splitGRPCFrame(raw)
		if err != nil {
			return err
		}
		message, err := s.decodeUnary(ctx, raw[:len(raw)-len(remaining)], encoding)
		if err != nil {
			return err
		}
		decoded += len(message)
		if decoded > maxCapturedBody {
			return errGRPCSize
		}
		raw = remaining
	}
	return nil
}
func (s *rewriteScope) encodeUnary(raw []byte, encoding string) ([]byte, error) {
	payload := raw
	flag := byte(0)
	if encoding != "" && encoding != "identity" {
		compressed := s.buffer()
		writer, err := grpcCompressionWriter(rewriteWriter{buffer: compressed}, encoding)
		if err != nil {
			return nil, err
		}
		_, writeErr := writer.Write(raw)
		if err := errors.Join(writeErr, writer.Close()); err != nil {
			return nil, err
		}
		payload = compressed.Bytes()
		flag = 1
	}
	if len(payload) > maxCapturedBody-5 {
		return nil, errRewriteSize
	}
	buffer := s.buffer()
	if !buffer.reserve(len(payload) + 5) {
		return nil, errRewriteMemory
	}
	buffer.data = append(buffer.data, flag, 0, 0, 0, 0)
	binary.BigEndian.PutUint32(buffer.data[1:5], uint32(len(payload)))
	buffer.data = append(buffer.data, payload...)
	return buffer.Bytes(), nil
}
func (s *rewriteScope) patch(ctx context.Context, rule Rule, compiled *compiledRule, raw []byte, contentEncoding, grpcEncoding string) ([]byte, error) {
	body, err := s.decode(ctx, raw, contentEncoding)
	if err != nil {
		return nil, err
	}
	if rule.Action == "jsonPatch" {
		return patchJSON(s, rule, body)
	}
	if rule.Grpc {
		body, err = s.decodeUnary(ctx, body, grpcEncoding)
		if err != nil {
			return nil, err
		}
	}
	scratch := len(body)*32 + 4096
	for _, patch := range rule.Patches {
		scratch += len(patch.Value) * 8
	}
	release, err := s.scratch(scratch)
	if err != nil {
		return nil, err
	}
	defer release()
	if compiled == nil || compiled.schemas == nil {
		return nil, errors.New("COMPILED_SCHEMA_REQUIRED")
	}
	message, err := compiled.schemas.patchMessage(rule.MessageType, body, rule.Patches)
	if err != nil {
		return nil, err
	}
	output, err := s.allocated(proto.Size(message), func() ([]byte, error) { return proto.MarshalOptions{Deterministic: true}.Marshal(message) })
	if err != nil {
		return nil, err
	}
	body = output.Bytes()
	if rule.Grpc {
		return s.encodeUnary(body, grpcEncoding)
	}
	return body, nil
}
