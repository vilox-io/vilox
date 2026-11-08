package netplane

import (
	"encoding/base64"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// Terminal metadata has one owner: rule.Trailers. It is never inferred from
// an HTTP status, an initial header or an omitted value.
func validateGRPCMock(rule Rule) error {
	if !rule.Grpc || rule.Action != "mock" {
		if rule.Trailers != nil || rule.GrpcTrailersOnly != nil {
			return errors.New("gRPC terminal metadata requires a gRPC mock")
		}
		return nil
	}
	if rule.Status != http.StatusOK || rule.Method != http.MethodPost || rule.GrpcTrailersOnly == nil {
		return errors.New("gRPC mock requires POST, HTTP 200 and explicit terminal shape")
	}
	for name, values := range rule.Headers {
		if *rule.GrpcTrailersOnly {
			if _, exists := rule.Trailers[strings.ToLower(name)]; exists {
				return errors.New("trailers-only metadata cannot overwrite an initial header")
			}
		}
		switch strings.ToLower(name) {
		case "grpc-status", "grpc-message", "grpc-status-details-bin", "trailer":
			return errors.New("gRPC terminal metadata cannot appear in initial headers")
		case "content-type":
			if len(values) != 1 {
				return errors.New("gRPC mock requires one gRPC content type")
			}
			_, _, err := mime.ParseMediaType(values[0])
			if err != nil || !grpcMediaType(values[0]) {
				return errors.New("gRPC mock requires a gRPC content type")
			}
		}
	}
	status, err := grpcMockStatus(rule)
	if err != nil {
		return err
	}
	headerSize := 0
	for name, values := range rule.Trailers {
		if name == "" || len(values) == 0 {
			return errors.New("gRPC terminal metadata requires nonempty names and value arrays")
		}
		for _, c := range name {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-' || c == '.') {
				return errors.New("gRPC terminal metadata names must be canonical lowercase")
			}
		}
		switch name {
		case "connection", "keep-alive", "proxy-connection", "proxy-authenticate", "proxy-authorization", "transfer-encoding", "content-length", "content-type", "te", "trailer", "upgrade", "host":
			return errors.New("HTTP framing fields cannot appear in gRPC terminal metadata")
		}
		if strings.HasPrefix(name, "grpc-") && name != "grpc-status" && name != "grpc-message" && name != "grpc-status-details-bin" {
			return errors.New("unsupported reserved gRPC terminal metadata")
		}
		if (name == "grpc-message" || name == "grpc-status-details-bin") && len(values) != 1 {
			return errors.New("gRPC status metadata requires one value")
		}
		for _, value := range values {
			headerSize += len(name) + len(value) + 32
			if headerSize > http.DefaultMaxHeaderBytes {
				return errors.New("gRPC terminal metadata exceeds header budget")
			}
			for _, c := range value {
				if c < 0x20 || c > 0x7e {
					return errors.New("gRPC terminal metadata requires printable ASCII wire values")
				}
			}
			if strings.TrimSpace(value) != value {
				return errors.New("gRPC terminal metadata cannot contain surrounding whitespace")
			}
			if name == "grpc-message" {
				decoded, e := url.PathUnescape(value)
				if e != nil || !utf8.ValidString(decoded) {
					return errors.New("invalid gRPC percent-encoded status message")
				}
			}
			if strings.HasSuffix(name, "-bin") {
				parts := strings.Split(value, ",")
				if name == "grpc-status-details-bin" && (status == 0 || len(parts) != 1) {
					return errors.New("gRPC rich error requires one non-OK status payload")
				}
				for _, part := range parts {
					data, e := grpcBinaryValue(strings.TrimSpace(part))
					if e != nil {
						return e
					}
					if name == "grpc-status-details-bin" {
						if e := validateGRPCRichStatus(data, status); e != nil {
							return e
						}
					}
				}
			}
		}
	}
	responseSchema := (len(rule.SchemaSources) != 0 || len(rule.SchemaRoots) != 0 || rule.SchemaDescriptorBase64 != "") && (rule.RequestBody == nil || rule.RequestBody.MessageType == "")
	if *rule.GrpcTrailersOnly && (rule.Body != "" || rule.BodyBase64 != "" || rule.MessageType != "" || responseSchema || len(rule.Patches) != 0) {
		return errors.New("trailers-only gRPC mock requires no message payload")
	}
	return nil
}

func grpcMockStatus(rule Rule) (int, error) {
	values := rule.Trailers["grpc-status"]
	if len(values) != 1 {
		return 0, errors.New("gRPC mock requires one explicit terminal grpc-status")
	}
	status, err := strconv.Atoi(values[0])
	if err != nil || status < 0 || status > 16 || strconv.Itoa(status) != values[0] {
		return 0, errors.New("invalid canonical gRPC terminal status")
	}
	return status, nil
}

func grpcBinaryValue(value string) ([]byte, error) {
	encoding := base64.RawStdEncoding.Strict()
	if strings.Contains(value, "=") {
		encoding = base64.StdEncoding.Strict()
	}
	data, err := encoding.DecodeString(value)
	if err != nil {
		return nil, errors.New("invalid base64 gRPC binary metadata")
	}
	return data, nil
}

// google.rpc.Status has a fixed wire contract: int32 code=1, string message=2,
// repeated Any details=3. Unknown fields/details stay opaque. A caller-provided
// descriptor cannot redefine the terminal status or conceal a conflicting code.
func validateGRPCRichStatus(data []byte, expected int) error {
	code, seen := uint64(0), false
	for len(data) > 0 {
		number, kind, n := protowire.ConsumeTag(data)
		if n < 0 {
			return errors.New("invalid gRPC rich status protobuf")
		}
		data = data[n:]
		if number == 1 {
			if kind != protowire.VarintType || seen {
				return errors.New("invalid gRPC rich status code")
			}
			code, n = protowire.ConsumeVarint(data)
			seen = true
		} else if number == 2 {
			if kind != protowire.BytesType {
				return errors.New("invalid gRPC rich status message")
			}
			var value []byte
			value, n = protowire.ConsumeBytes(data)
			if n >= 0 && !utf8.Valid(value) {
				return errors.New("invalid gRPC rich status UTF-8")
			}
		} else if number == 3 {
			if kind != protowire.BytesType {
				return errors.New("invalid gRPC rich status details")
			}
			var value []byte
			value, n = protowire.ConsumeBytes(data)
			if n >= 0 {
				var detail anypb.Any
				if err := proto.Unmarshal(value, &detail); err != nil {
					return errors.New("invalid gRPC rich status Any envelope")
				}
			}
		} else {
			n = protowire.ConsumeFieldValue(number, kind, data)
		}
		if n < 0 {
			return errors.New("invalid gRPC rich status protobuf")
		}
		data = data[n:]
	}
	if code != uint64(expected) {
		return errors.New("gRPC rich status contradicts grpc-status")
	}
	return nil
}
