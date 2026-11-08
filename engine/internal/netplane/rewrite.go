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
func mockReader(rule Rule, compiled *compiledRule) (io.Reader, int, error) {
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
	if compiled == nil || !compiled.mock {
		return nil, 0, errors.New("COMPILED_MOCK_REQUIRED")
	}
	return bytes.NewReader(compiled.wire), len(compiled.wire), nil
}

func validateMockWire(ctx context.Context, rule Rule, scope *rewriteScope) error {
	if rule.BodyBase64 != "" {
		input, err := scope.read(ctx, base64.NewDecoder(base64.StdEncoding, strings.NewReader(rule.BodyBase64)))
		if err != nil {
			return err
		}
		if rule.Grpc {
			err = scope.validateGRPCWire(ctx, input.buffer.Bytes(), ruleHeader(rule, "Grpc-Encoding"))
		}
		return err
	}
	if len(rule.Body) > maxCapturedBody {
		return errRewriteSize
	}
	if rule.Grpc {
		_, err := mockBodyWithSchemas(ctx, rule, nil)
		return err
	}
	return nil
}

func mockBody(ctx context.Context, rule Rule) ([]byte, error) {
	var schemas *Schemas
	if rule.MessageType != "" && rule.BodyBase64 == "" {
		var err error
		schemas, err = LoadProto(ctx, rule.SchemaSources, rule.SchemaRoots, rule.SchemaDescriptorBase64)
		if err != nil {
			return nil, err
		}
	}
	return mockBodyWithSchemas(ctx, rule, schemas)
}

func mockBodyWithSchemas(ctx context.Context, rule Rule, schemas *Schemas) ([]byte, error) {
	if rule.Grpc {
		_, err := grpcMockStatus(rule)
		if err != nil || rule.GrpcTrailersOnly == nil {
			return nil, errors.New("gRPC mock requires explicit terminal metadata and shape")
		}
		if *rule.GrpcTrailersOnly || rule.Body == "" && rule.BodyBase64 == "" && rule.MessageType == "" {
			return []byte{}, nil
		}
	}
	if rule.BodyBase64 != "" {
		body, e := base64.StdEncoding.DecodeString(rule.BodyBase64)
		if e != nil || len(body) > 32<<20 {
			return nil, errors.New("invalid mock wire body")
		}
		if rule.Grpc {
			if _, e = DecodeGRPC(body, ruleHeader(rule, "Grpc-Encoding")); e != nil {
				return nil, e
			}
		}
		return body, nil
	}
	body := []byte(rule.Body)
	if rule.MessageType != "" {
		if schemas == nil {
			return nil, errors.New("COMPILED_SCHEMA_REQUIRED")
		}
		var e error
		body, e = schemas.FromJSON(rule.MessageType, body)
		if e != nil {
			return nil, e
		}
		if rule.Grpc {
			return EncodeUnary(body, ruleHeader(rule, "Grpc-Encoding"))
		}
	} else if rule.Grpc {
		return nil, errors.New("gRPC mock requires frozen message descriptor or explicit valid framed wire bytes")
	}
	return body, nil
}
