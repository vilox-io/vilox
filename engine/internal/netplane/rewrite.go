package netplane

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"strings"
)

func ruleHeader(rule Rule, name string) string {
	for key, value := range rule.Headers {
		if strings.EqualFold(key, name) && len(value) > 0 {
			return value[0]
		}
	}
	return ""
}

// Immutable plain/wire mocks can stream without allocating another body-sized
// buffer. Capture memory pressure therefore cannot change a valid static mock.
func mockReader(ctx context.Context, rule Rule, scope *rewriteScope) (io.Reader, int, error) {
	if rule.BodyBase64 != "" {
		characters, padding := 0, 0
		for _, value := range rule.BodyBase64 {
			if value == '\r' || value == '\n' {
				continue
			}
			characters++
			if value == '=' {
				padding++
			}
		}
		return base64.NewDecoder(base64.StdEncoding, strings.NewReader(rule.BodyBase64)), characters/4*3 - padding, nil
	}
	if rule.MessageType == "" {
		return strings.NewReader(rule.Body), len(rule.Body), nil
	}
	buffer, err := scope.allocated(len(rule.Body)*8+4096, func() ([]byte, error) { return mockBody(ctx, rule) })
	if err != nil {
		return nil, 0, err
	}
	return bytes.NewReader(buffer.Bytes()), buffer.Len(), nil
}

func mockBody(ctx context.Context, rule Rule) ([]byte, error) {
	if rule.Grpc {
		status, err := grpcMockStatus(rule)
		if err != nil || rule.GrpcTrailersOnly == nil {
			return nil, errors.New("gRPC mock requires explicit terminal metadata and shape")
		}
		if *rule.GrpcTrailersOnly || status != 0 && rule.Body == "" && rule.BodyBase64 == "" && rule.MessageType == "" {
			return []byte{}, nil
		}
	}
	if rule.BodyBase64 != "" {
		body, e := base64.StdEncoding.DecodeString(rule.BodyBase64)
		if e != nil || len(body) > 32<<20 {
			return nil, errors.New("invalid mock wire body")
		}
		if rule.Grpc {
			if _, e = DecodeUnary(body, ruleHeader(rule, "Grpc-Encoding")); e != nil {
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
		if rule.Grpc {
			return EncodeUnary(body, ruleHeader(rule, "Grpc-Encoding"))
		}
	} else if rule.Grpc {
		return nil, errors.New("gRPC mock requires frozen message descriptor or explicit valid unary wire bytes")
	}
	return body, nil
}
