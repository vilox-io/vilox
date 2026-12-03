package netplane

import (
	"context"
	"encoding/binary"
	"errors"
)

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
