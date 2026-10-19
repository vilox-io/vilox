package netplane

import (
	"context"
	"encoding/base64"
	"errors"
)

func mockBody(ctx context.Context, rule Rule) ([]byte, error) {
	if rule.BodyBase64 != "" {
		body, e := base64.StdEncoding.DecodeString(rule.BodyBase64)
		if e != nil || len(body) > 32<<20 {
			return nil, errors.New("invalid mock wire body")
		}
		if rule.GRPC {
			if _, e = DecodeUnary(body, rule.Headers["Grpc-Encoding"]); e != nil {
				return nil, e
			}
		}
		return body, nil
	}
	body := []byte(rule.Body)
	if rule.MessageType != "" {
		schemas, e := CompileProto(ctx, rule.SchemaSources, rule.SchemaRoots)
		if e != nil {
			return nil, e
		}
		body, e = schemas.FromJSON(rule.MessageType, body)
		if e != nil {
			return nil, e
		}
		if rule.GRPC {
			return EncodeUnary(body, rule.Headers["Grpc-Encoding"])
		}
	} else if rule.GRPC {
		return nil, errors.New("gRPC mock requires frozen message descriptor or explicit valid unary wire bytes")
	}
	return body, nil
}
func patchBody(ctx context.Context, rule Rule, raw []byte, contentEncoding, grpcEncoding string) ([]byte, error) {
	body, e := decodeBody(raw, contentEncoding)
	if e != nil {
		return nil, e
	}
	if rule.GRPC {
		body, e = DecodeUnary(body, grpcEncoding)
		if e != nil {
			return nil, e
		}
	}
	schemas, e := CompileProto(ctx, rule.SchemaSources, rule.SchemaRoots)
	if e != nil {
		return nil, e
	}
	body, e = schemas.Patch(rule.MessageType, body, rule.Patches)
	if e != nil {
		return nil, e
	}
	if rule.GRPC {
		body, e = EncodeUnary(body, grpcEncoding)
	}
	return body, e
}
