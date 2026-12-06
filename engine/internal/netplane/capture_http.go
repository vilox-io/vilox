package netplane

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math"
	"mime"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"

	"dev.vilox/engine/internal/contracts"
	"golang.org/x/net/http/httpguts"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

const maxCapturedBody = contracts.MaxCapturedBodyBytes

type requestMatch struct {
	request         *http.Request
	query           url.Values
	patterns        map[string]*regexp.Regexp
	sha256          string
	body            requestBodyMatcher
	bodyUnavailable bool
}

func ruleMatch(rule Rule, match *requestMatch) (bool, int) {
	r := match.request
	host := r.URL.Hostname()
	if host == "" {
		host = r.Host
	}
	if rule.Method != "" && !strings.EqualFold(rule.Method, r.Method) {
		return false, 0
	}
	if rule.URL != "" && rule.URL != r.URL.String() {
		return false, 0
	}
	if rule.Host != "" && !strings.EqualFold(rule.Host, host) {
		return false, 0
	}
	if rule.Path != "" && rule.Path != r.URL.Path {
		return false, 0
	}
	if rule.PathRegex != "" && !match.patterns[rule.PathRegex].MatchString(r.URL.Path) {
		return false, 0
	}
	for key, expected := range rule.RequestHeaders {
		if len(r.Header.Values(key)) == 0 || r.Header.Get(key) != expected {
			return false, 0
		}
	}
	if len(rule.Query) > 0 && match.query == nil {
		match.query = r.URL.Query()
	}
	for key, expected := range rule.Query {
		if _, present := match.query[key]; !present || match.query.Get(key) != expected {
			return false, 0
		}
	}
	score := 0
	if rule.Method != "" {
		score += 4
	}
	if rule.URL != "" {
		score += 12
	}
	if rule.Host != "" {
		score += 4
	}
	if rule.Path != "" {
		score += 4
	}
	if rule.PathRegex != "" {
		score += 2
	}
	score += len(rule.RequestHeaders) * 2
	score += len(rule.Query) * 2
	return true, score
}

type requestBodyMatcher struct {
	request  *http.Request
	wire     []byte
	decoded  []byte
	decoded2 bool
}

func (match *requestBodyMatcher) body() ([]byte, error) {
	if match.decoded2 {
		return match.decoded, nil
	}
	body, err := DecodeRequestPayload(match.wire, match.request.Header.Get("Content-Encoding"), match.request.Header.Get("Content-Type"), match.request.Header.Get("Grpc-Encoding"))
	if err != nil {
		return nil, err
	}
	match.decoded = body
	match.decoded2 = true
	return body, nil
}

// DecodeRequestPayload reduces one captured request body to its unary proto or
// HTTP payload: content-encoding first, then the gRPC frame envelope. Mock
// selection, request matching and field reads all query this same shape.
func DecodeRequestPayload(wire []byte, contentEncoding, contentType, grpcEncoding string) ([]byte, error) {
	body, err := DecodeHTTPContent(wire, contentEncoding)
	if err != nil {
		return nil, err
	}
	if grpcMediaType(contentType) {
		body, err = DecodeUnary(body, grpcEncoding)
		if err != nil {
			return nil, err
		}
	}
	if len(body) > maxCapturedBody {
		return nil, errRewriteSize
	}
	return body, nil
}

func selectRule(ctx context.Context, rules []Rule, match *requestMatch) (*Rule, error) {
	needsBody := false
	for index := range rules {
		if rules[index].RequestBody != nil || rules[index].RequestBodySHA256 != "" {
			needsBody = true
			break
		}
	}
	if needsBody && match.bodyUnavailable {
		return nil, errRewriteSize
	}
	var selected *Rule
	best := -1
	for index := range rules {
		matched, score := ruleMatch(rules[index], match)
		if !matched {
			continue
		}
		if rules[index].RequestBodySHA256 != "" {
			if match.sha256 == "" || rules[index].RequestBodySHA256 != match.sha256 {
				continue
			}
			score += 2
		}
		if rules[index].RequestBody != nil {
			body, err := match.body.body()
			if err != nil {
				return nil, err
			}
			matched, err := MatchBodyShape(ctx, rules[index].RequestBody, rules[index].SchemaSources, rules[index].SchemaRoots, rules[index].SchemaDescriptorBase64, body)
			if err != nil {
				return nil, err
			}
			if !matched {
				continue
			}
			score += requestBodySpecificity(rules[index].RequestBody)
		}
		if score > best {
			selected = &rules[index]
			best = score
		}
	}
	return selected, nil
}

// MatchBodyShape applies one request-body contract (scalar field equality plus
// array predicates) to a decoded unary proto or JSON payload. Mock selection
// and captured-request matching share this exact semantics.
func MatchBodyShape(ctx context.Context, shape *contracts.RequestBodyMatch, schemaSources map[string]string, schemaRoots []string, schemaDescriptorBase64 string, body []byte) (bool, error) {
	if shape == nil {
		return true, nil
	}
	var subject any
	var message protoreflect.MessageDescriptor
	if shape.MessageType == "" {
		value, err := strictJSON(body)
		if err != nil {
			return false, err
		}
		subject = value
	} else {
		schemas, err := LoadProto(ctx, schemaSources, schemaRoots, schemaDescriptorBase64)
		if err != nil {
			return false, err
		}
		descriptor, err := schemas.Files.FindDescriptorByName(protoreflect.FullName(shape.MessageType))
		if err != nil {
			return false, err
		}
		var ok bool
		message, ok = descriptor.(protoreflect.MessageDescriptor)
		if !ok {
			return false, errors.New("REQUEST_MESSAGE_TYPE_REQUIRED")
		}
		dynamic := dynamicpb.NewMessage(message)
		if err := (proto.UnmarshalOptions{RecursionLimit: jsonRewriteDepth}).Unmarshal(body, dynamic); err != nil {
			return false, err
		}
		subject = dynamic.ProtoReflect()
	}
	fields, err := compileRequestFields(shape.Fields)
	if err != nil {
		return false, err
	}
	if message != nil {
		for _, field := range fields {
			descriptor, _, err := protoPathDescriptor(message, field.tokens)
			if err != nil || descriptor == nil {
				return false, err
			}
		}
	}
	matched, err := matchRequestFields(fields, subject)
	if err != nil || !matched {
		return false, err
	}
	arrays, err := compileRequestArrays(shape.Arrays)
	if err != nil {
		return false, err
	}
	for index := range arrays {
		matched, err := arrays[index].matches(subject)
		if err != nil || !matched {
			return false, err
		}
	}
	return true, nil
}

func requestBodySpecificity(body *contracts.RequestBodyMatch) int {
	if body == nil {
		return 0
	}
	score := 0
	fields, _ := compileRequestFields(body.Fields)
	score += len(fields) * 2
	for _, array := range body.Arrays {
		fields, _ := compileRequestFields(array.Fields)
		score += (1 + len(fields)) * 2
	}
	return score
}

type requestField struct {
	tokens   []string
	expected any
}

type requestArray struct {
	tokens   []string
	minItems int64
	fields   []requestField
}

func compileRequestFields(raw json.RawMessage) ([]requestField, error) {
	if len(raw) == 0 {
		return nil, nil
	}
	value, err := strictJSON(raw)
	if err != nil {
		return nil, err
	}
	fields, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("REQUEST_FIELDS_REQUIRED")
	}
	keys := make([]string, 0, len(fields))
	for key := range fields {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	compiled := make([]requestField, 0, len(fields))
	for _, key := range keys {
		tokens, err := pointerTokens(key)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, requestField{tokens: tokens, expected: fields[key]})
	}
	return compiled, nil
}

func compileRequestArrays(raw []contracts.RequestBodyArrayMatch) ([]requestArray, error) {
	compiled := make([]requestArray, 0, len(raw))
	for _, array := range raw {
		tokens, err := pointerTokens(array.Path)
		if err != nil {
			return nil, err
		}
		fields, err := compileRequestFields(array.Fields)
		if err != nil {
			return nil, err
		}
		compiled = append(compiled, requestArray{tokens: tokens, minItems: array.MinItems, fields: fields})
	}
	return compiled, nil
}

func matchRequestFields(fields []requestField, decoded any) (bool, error) {
	for _, field := range fields {
		var actual any
		var found bool
		var err error
		if message, ok := decoded.(protoreflect.Message); ok {
			actual, found = protobufField(message, field.tokens)
		} else {
			actual, found, err = readJSONField(decoded, field.tokens)
		}
		if err != nil {
			return false, err
		}
		if !found {
			return false, nil
		}
		equal, err := jsonEqual(actual, field.expected)
		if err != nil || !equal {
			return false, err
		}
	}
	return true, nil
}

func (array *requestArray) matches(decoded any) (bool, error) {
	if message, ok := decoded.(protoreflect.Message); ok {
		value, field, collection, found := protobufPath(message, array.tokens)
		if !found || !collection || !field.IsList() {
			return false, nil
		}
		items := value.List()
		if int64(items.Len()) < array.minItems {
			return false, nil
		}
		for index := 0; index < items.Len(); index++ {
			var item any
			if field.Message() != nil {
				item = items.Get(index).Message()
			} else {
				item = protobufScalar(items.Get(index), field)
			}
			matched, err := matchRequestFields(array.fields, item)
			if err != nil || !matched {
				return false, err
			}
		}
		return true, nil
	}
	value, found, err := readJSONField(decoded, array.tokens)
	if err != nil || !found {
		return false, err
	}
	items, ok := value.([]any)
	if !ok || int64(len(items)) < array.minItems {
		return false, nil
	}
	for _, item := range items {
		matched, err := matchRequestFields(array.fields, item)
		if err != nil || !matched {
			return false, err
		}
	}
	return true, nil
}

func validateRequestBodyMatch(ctx context.Context, rule Rule) error {
	if rule.RequestBody == nil {
		return nil
	}
	fields, err := compileRequestFields(rule.RequestBody.Fields)
	if err != nil {
		return err
	}
	arrays, err := compileRequestArrays(rule.RequestBody.Arrays)
	if err != nil {
		return err
	}
	if rule.RequestBody.MessageType == "" {
		return nil
	}
	schemas, err := LoadProto(ctx, rule.SchemaSources, rule.SchemaRoots, rule.SchemaDescriptorBase64)
	if err != nil {
		return err
	}
	descriptor, err := schemas.Files.FindDescriptorByName(protoreflect.FullName(rule.RequestBody.MessageType))
	if err != nil {
		return err
	}
	message, ok := descriptor.(protoreflect.MessageDescriptor)
	if !ok {
		return errors.New("REQUEST_MESSAGE_TYPE_REQUIRED")
	}
	for _, field := range fields {
		descriptor, collection, err := protoPathDescriptor(message, field.tokens)
		if err != nil || collection || descriptor == nil || descriptor.Message() != nil {
			return errors.New("REQUEST_FIELD_SCALAR_REQUIRED")
		}
	}
	for _, array := range arrays {
		field, _, err := protoPathDescriptor(message, array.tokens)
		if err != nil || field == nil || !field.IsList() {
			return errors.New("REQUEST_FIELD_ARRAY_REQUIRED")
		}
		for _, item := range array.fields {
			if field.Message() == nil {
				if len(item.tokens) != 0 {
					return errors.New("REQUEST_FIELD_NOT_A_MESSAGE")
				}
				continue
			}
			if err := validateProtoFieldPath(field.Message(), item.tokens); err != nil {
				return err
			}
		}
	}
	return nil
}

func validateProtoFieldPath(message protoreflect.MessageDescriptor, tokens []string) error {
	field, collection, err := protoPathDescriptor(message, tokens)
	if err != nil {
		return err
	}
	if field == nil || collection || field.Message() != nil {
		return errors.New("REQUEST_FIELD_SCALAR_REQUIRED")
	}
	return nil
}

func protoPathDescriptor(message protoreflect.MessageDescriptor, tokens []string) (protoreflect.FieldDescriptor, bool, error) {
	for len(tokens) > 0 {
		field := message.Fields().ByName(protoreflect.Name(tokens[0]))
		if field == nil {
			return nil, false, errors.New("REQUEST_FIELD_UNKNOWN")
		}
		tokens = tokens[1:]
		if len(tokens) == 0 {
			return field, field.IsList() || field.IsMap(), nil
		}
		if field.IsList() || field.IsMap() {
			tokens = tokens[1:]
			if field.IsMap() {
				field = field.MapValue()
			}
		}
		if len(tokens) == 0 {
			return field, false, nil
		}
		message = field.Message()
		if message == nil {
			return nil, false, errors.New("REQUEST_FIELD_NOT_A_MESSAGE")
		}
	}
	return nil, false, nil
}

func protobufField(message protoreflect.Message, tokens []string) (any, bool) {
	value, field, collection, found := protobufPath(message, tokens)
	if !found || collection {
		return nil, false
	}
	return protobufScalar(value, field), true
}

func protobufPath(message protoreflect.Message, tokens []string) (protoreflect.Value, protoreflect.FieldDescriptor, bool, bool) {
	for len(tokens) > 0 {
		field := message.Descriptor().Fields().ByName(protoreflect.Name(tokens[0]))
		if field == nil {
			return protoreflect.Value{}, nil, false, false
		}
		tokens = tokens[1:]
		value := message.Get(field)
		if len(tokens) == 0 {
			return value, field, field.IsList() || field.IsMap(), true
		}
		if field.IsList() {
			index, err := arrayIndex(tokens[0], value.List().Len(), false)
			if err != nil {
				return protoreflect.Value{}, nil, false, false
			}
			value = value.List().Get(index)
			tokens = tokens[1:]
		} else if field.IsMap() {
			key := tokens[0]
			tokens = tokens[1:]
			var mapKey protoreflect.MapKey
			switch field.MapKey().Kind() {
			case protoreflect.StringKind:
				mapKey = protoreflect.ValueOfString(key).MapKey()
			case protoreflect.BoolKind:
				if key != "true" && key != "false" {
					return protoreflect.Value{}, nil, false, false
				}
				mapKey = protoreflect.ValueOfBool(key == "true").MapKey()
			case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
				number, err := strconv.ParseInt(key, 10, 32)
				if err != nil || strconv.FormatInt(number, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mapKey = protoreflect.ValueOfInt32(int32(number)).MapKey()
			case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
				number, err := strconv.ParseInt(key, 10, 64)
				if err != nil || strconv.FormatInt(number, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mapKey = protoreflect.ValueOfInt64(number).MapKey()
			case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
				number, err := strconv.ParseUint(key, 10, 32)
				if err != nil || strconv.FormatUint(number, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mapKey = protoreflect.ValueOfUint32(uint32(number)).MapKey()
			default:
				number, err := strconv.ParseUint(key, 10, 64)
				if err != nil || strconv.FormatUint(number, 10) != key {
					return protoreflect.Value{}, nil, false, false
				}
				mapKey = protoreflect.ValueOfUint64(number).MapKey()
			}
			if !value.Map().Has(mapKey) {
				return protoreflect.Value{}, nil, false, false
			}
			value = value.Map().Get(mapKey)
			field = field.MapValue()
		}
		if len(tokens) == 0 {
			return value, field, false, true
		}
		if field.Message() == nil {
			return protoreflect.Value{}, nil, false, false
		}
		message = value.Message()
	}
	return protoreflect.Value{}, nil, false, false
}

func protobufScalar(value protoreflect.Value, field protoreflect.FieldDescriptor) any {
	switch field.Kind() {
	case protoreflect.BoolKind:
		return value.Bool()
	case protoreflect.StringKind:
		return value.String()
	case protoreflect.BytesKind:
		return base64.StdEncoding.EncodeToString(value.Bytes())
	case protoreflect.Int64Kind, protoreflect.Sint64Kind, protoreflect.Sfixed64Kind:
		return strconv.FormatInt(value.Int(), 10)
	case protoreflect.Uint64Kind, protoreflect.Fixed64Kind:
		return strconv.FormatUint(value.Uint(), 10)
	case protoreflect.Int32Kind, protoreflect.Sint32Kind, protoreflect.Sfixed32Kind:
		return json.Number(strconv.FormatInt(value.Int(), 10))
	case protoreflect.Uint32Kind, protoreflect.Fixed32Kind:
		return json.Number(strconv.FormatUint(value.Uint(), 10))
	case protoreflect.EnumKind:
		if named := field.Enum().Values().ByNumber(value.Enum()); named != nil {
			return string(named.Name())
		}
		return json.Number(strconv.FormatInt(int64(value.Enum()), 10))
	case protoreflect.FloatKind, protoreflect.DoubleKind:
		number := value.Float()
		if math.IsNaN(number) {
			return "NaN"
		}
		if math.IsInf(number, 1) {
			return "Infinity"
		}
		if math.IsInf(number, -1) {
			return "-Infinity"
		}
		bits := 64
		if field.Kind() == protoreflect.FloatKind {
			bits = 32
		}
		return json.Number(strconv.FormatFloat(number, 'g', -1, bits))
	}
	return nil
}

func headerMap(header map[string][]string) map[string]string {
	result := map[string]string{}
	for name, values := range header {
		result[name] = strings.Join(values, ", ")
	}
	return result
}

func removeHop(header http.Header) {
	for _, value := range header.Values("Connection") {
		for _, name := range strings.Split(value, ",") {
			header.Del(strings.TrimSpace(name))
		}
	}
	for _, name := range []string{"Connection", "Proxy-Connection", "Proxy-Authorization", "Proxy-Authenticate", "Keep-Alive", "TE", "Trailer", "Transfer-Encoding", "Upgrade"} {
		header.Del(name)
	}
}

func removeRequestHop(outgoing, incoming http.Header) {
	removeHop(outgoing)
	if httpguts.HeaderValuesContainsToken(incoming.Values("Te"), "trailers") {
		outgoing.Set("Te", "trailers")
	}
}

func grpcMediaType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && strings.HasPrefix(strings.ToLower(mediaType), "application/grpc")
}

func jsonMediaType(contentType string) bool {
	mediaType, _, err := mime.ParseMediaType(contentType)
	return err == nil && (mediaType == "application/json" || strings.HasSuffix(mediaType, "+json"))
}

type bufferedConn struct {
	net.Conn
	reader *bufio.Reader
}

func (c *bufferedConn) Read(body []byte) (int, error) { return c.reader.Read(body) }

type oneListener struct {
	conn net.Conn
	done chan struct{}
	once sync.Once
}

func (l *oneListener) Accept() (net.Conn, error) {
	var conn net.Conn
	l.once.Do(func() { conn = l.conn })
	if conn != nil {
		return &notifyConn{Conn: conn, done: l.done}, nil
	}
	<-l.done
	return nil, net.ErrClosed
}

func (l *oneListener) Close() error {
	err := l.conn.Close()
	select {
	case <-l.done:
	default:
		close(l.done)
	}
	return err
}

func (l *oneListener) Addr() net.Addr { return l.conn.LocalAddr() }

type notifyConn struct {
	net.Conn
	done chan struct{}
	once sync.Once
}

func (c *notifyConn) Close() error {
	err := c.Conn.Close()
	c.once.Do(func() {
		select {
		case <-c.done:
		default:
			close(c.done)
		}
	})
	return err
}
