// vilox-bilibili is an optional business CLI extension. Remote reads and SDK
// connections require explicit commands; decoding never mutates its evidence.
package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"sort"
	"strings"
	"syscall"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili"
	"dev.vilox/engine/extensions/bilibili/internal/netplane"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

const maxInput = 64 << 20

func main() { os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr)) }

func run(args []string, input io.Reader, output, diagnostics io.Writer) int {
	flags := flag.NewFlagSet("bilibili", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	streamEncoding := flags.String("encoding", "identity", "stream transport encoding for moss stream")
	descriptor := flags.String("descriptor", "", "optional local FileDescriptorSet (.desc)")
	descriptorCommit := flags.String("commit", "", "protocol source commit for descriptor")
	flags.Usage = func() {
		fmt.Fprintln(diagnostics, "vilox bilibili <command> <operation> [options]")
		fmt.Fprintln(diagnostics, "Commands: flow decode/stream, environment plan, hassan fetch/rules/import, legacy import, ad correlate/query, wise audit, export curl/grpcurl, image preview, bsr fetch/references, descriptor, goblin, schema compile, method resolve, grpc decode/encode, headers decode, mock error, neuron decode/query, moss decode/rewrite/stream, resolve-app, search, read, publish, tapd read, fawkes download")
		fmt.Fprintln(diagnostics, "JSON commands read one object; flow stream uses JSONL; moss stream reads framed bytes.")
		flags.PrintDefaults()
	}
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		flags.Usage()
		return 0
	}
	single := args[0] == "descriptor" || args[0] == "resolve-app" || args[0] == "search" || args[0] == "read" || args[0] == "publish" || args[0] == "goblin"
	if len(args) < 2 && !single {
		flags.Usage()
		return 64
	}
	if len(args) == 2 && (args[1] == "--help" || args[1] == "-h") {
		flags.Usage()
		return 0
	}
	if strings.HasPrefix(args[0], "-") || !single && strings.HasPrefix(args[1], "-") {
		flags.Usage()
		return 64
	}
	command, rest := args[0], args[1:]
	if !single {
		command, rest = strings.Join(args[:2], " "), args[2:]
	}
	if err := flags.Parse(rest); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 64
	}
	if flags.NArg() != 0 {
		fmt.Fprintln(diagnostics, "BILIBILI_UNEXPECTED_POSITIONAL_ARGUMENT:", strings.Join(flags.Args(), " "))
		return 64
	}
	if command == "descriptor" {
		if *descriptorCommit == "" {
			fmt.Fprintln(diagnostics, "BILIBILI_DESCRIPTOR_ARGUMENTS_REQUIRED")
			return 64
		}
		result, err := bilibili.CompileDescriptor(context.Background(), *descriptorCommit)
		if err != nil {
			fmt.Fprintln(diagnostics, err)
			return 65
		}
		if err := json.NewEncoder(output).Encode(result); err != nil {
			fmt.Fprintln(diagnostics, err)
			return 74
		}
		return 0
	}
	if command == "flow stream" {
		if err := serveFlowStream(context.Background(), input, output, *descriptor); err != nil {
			fmt.Fprintln(diagnostics, err)
			return 65
		}
		return 0
	}
	if command == "moss stream" {
		if err := streamMoss(context.Background(), input, output, *descriptor, *streamEncoding); err != nil {
			if errors.Is(err, netplane.ErrGRPCCompression) {
				err = fmt.Errorf("UNSUPPORTED_ENCODING: %w", err)
			}
			fmt.Fprintln(diagnostics, err)
			return 65
		}
		return 0
	}
	data, err := io.ReadAll(io.LimitReader(input, maxInput+1))
	if err != nil || len(data) > maxInput {
		fmt.Fprintln(diagnostics, "BILIBILI_INPUT_TOO_LARGE_OR_UNREADABLE")
		return 65
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := execute(ctx, command, data, *descriptor)
	if err != nil {
		if errors.Is(err, netplane.ErrGRPCCompression) {
			err = fmt.Errorf("UNSUPPORTED_ENCODING: %w", err)
		}
		fmt.Fprintln(diagnostics, err)
		return 65
	}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		fmt.Fprintln(diagnostics, err)
		return 74
	}
	// oracle.py exited 65 when the original field/count assertions were not
	// satisfied in the window, so callers can branch on the audit verdict
	// without parsing the document. The result is still written first.
	if command == "wise audit" {
		if audit, ok := result.(bilibili.WiseAuditResult); ok && !audit.OriginalAssertionsSatisfiedInThisWindow {
			return 65
		}
	}
	return 0
}

func parse(data []byte, target any) error {
	if trimmed := bytes.TrimSpace(data); len(trimmed) == 0 || trimmed[0] != '{' {
		return errors.New("BILIBILI_INPUT_REQUIRES_ONE_OBJECT")
	}
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(target); err != nil {
		return fmt.Errorf("BILIBILI_INPUT_INVALID: %w", err)
	}
	if decoder.Decode(new(any)) != io.EOF {
		return errors.New("BILIBILI_INPUT_REQUIRES_ONE_OBJECT")
	}
	return nil
}

func registry(ctx context.Context, descriptor string) (*netplane.Schemas, error) {
	return registryWithBytes(ctx, descriptor, nil)
}

func registryWithBytes(ctx context.Context, descriptor string, data []byte) (*netplane.Schemas, error) {
	if descriptor != "" && data != nil {
		return nil, errors.New("BILIBILI_DESCRIPTOR_SOURCE_CONFLICT")
	}
	sources, roots, err := bilibili.ProtocolSchemas()
	if err != nil {
		return nil, err
	}
	builtin, err := netplane.CompileProto(ctx, sources, roots)
	if err != nil || descriptor == "" && data == nil {
		return builtin, err
	}
	if descriptor != "" {
		file, openErr := os.Open(descriptor)
		if openErr != nil {
			return nil, openErr
		}
		defer file.Close()
		data, err = io.ReadAll(io.LimitReader(file, 16<<20+1))
	}
	if err != nil || len(data) > 16<<20 {
		return nil, errors.New("BILIBILI_DESCRIPTOR_UNREADABLE_OR_TOO_LARGE")
	}
	imported, err := netplane.DescriptorSet(data)
	if err != nil {
		return nil, err
	}
	files := new(protoregistry.Files)
	imported.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		err = files.RegisterFile(file)
		return err == nil
	})
	if err != nil {
		return nil, err
	}
	builtin.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		if _, exists := files.FindFileByPath(file.Path()); exists == nil {
			return true
		}
		err = files.RegisterFile(file)
		return err == nil
	})
	return &netplane.Schemas{Files: files}, err
}

func execute(ctx context.Context, command string, data []byte, descriptor string) (any, error) {
	if command == "resolve-app" {
		var input bilibili.ResolveAppInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.ResolveApp(ctx, input)
	}
	if command == "goblin" {
		input, err := parseGoblinInput(data)
		if err != nil {
			return nil, err
		}
		return callGoblin(ctx, input)
	}
	if command == "search" {
		var input bilibili.SearchInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.SearchSources(ctx, input)
	}
	if command == "read" {
		var input struct {
			Ref    string `json:"ref"`
			Commit string `json:"commit"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.ReadSource(ctx, input.Ref, input.Commit)
	}
	if command == "publish" {
		var input bilibili.PublishInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.PublishKnowledge(ctx, input)
	}
	if command == "tapd read" {
		var input bilibili.TapdInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.TapdRead(ctx, input)
	}
	if command == "fawkes download" {
		var input bilibili.FawkesDownloadInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.FawkesDownload(ctx, input)
	}
	if command == "flow decode" {
		return flowDecode(ctx, data, descriptor)
	}
	if command == "environment plan" {
		var input bilibili.EnvironmentInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.PlanEnvironment(input)
	}
	if command == "environment resolve" {
		return resolveEnvironment(ctx, data)
	}
	if command == "ad correlate" {
		var input bilibili.CorrelationInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.InjectCorrelation(input)
	}
	if command == "wise audit" {
		var input bilibili.WiseAuditInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.AuditWise(input)
	}
	if result, handled, err := remoteCommand(ctx, command, data); handled {
		return result, err
	}
	if command == "schema compile" {
		var input struct {
			Sources map[string]string `json:"sources"`
			Roots   []string          `json:"roots"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		schemas, err := netplane.CompileProto(ctx, input.Sources, input.Roots)
		if err != nil {
			return nil, err
		}
		set := &descriptorpb.FileDescriptorSet{}
		schemas.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
			set.File = append(set.File, protodesc.ToFileDescriptorProto(file))
			return true
		})
		sort.Slice(set.File, func(i, j int) bool { return set.File[i].GetName() < set.File[j].GetName() })
		encoded, err := proto.MarshalOptions{Deterministic: true}.Marshal(set)
		return map[string]any{"descriptorBase64": encoded}, err
	}
	schemas, err := registry(ctx, descriptor)
	if err != nil {
		return nil, err
	}
	protocol, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		return nil, err
	}
	switch command {
	case "export curl", "export grpcurl":
		var input bilibili.ExportInput
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return protocol.ExportCommand(strings.TrimPrefix(command, "export "), input)
	case "image preview":
		var input struct {
			Body []byte `json:"bodyBase64"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.AVIFPreview(input.Body)
	case "hassan import", "legacy import":
		if command == "hassan import" {
			var input struct {
				BaseURL          string            `json:"baseUrl"`
				AuthorizationEnv string            `json:"authorizationEnv,omitempty"`
				Environment      string            `json:"environment"`
				Rules            []json.RawMessage `json:"rules,omitempty"`
			}
			if err := parse(data, &input); err != nil {
				return nil, err
			}
			records := input.Rules
			if records == nil {
				if input.Environment == "" {
					return nil, errors.New("BILIBILI_HASSAN_ENVIRONMENT_REQUIRED")
				}
				if input.BaseURL == "" {
					input.BaseURL = "http://hassan.bilibili.co"
				}
				var err error
				records, err = (bilibili.RemoteClient{Config: bilibili.RemoteConfig{BaseURL: input.BaseURL, AuthorizationEnv: input.AuthorizationEnv}}).HassanRules(ctx, input.Environment)
				if err != nil {
					return nil, err
				}
			}
			export, err := protocol.HassanLibrary(records)
			if err != nil {
				return nil, err
			}
			for _, skip := range export.Skipped {
				if skip.Name == input.Environment {
					return export, nil
				}
			}
			export.Skipped = append([]bilibili.MigrationSkip{{Name: input.Environment, Reason: "Hassan 代理环境交给网络环境设置，不导入 Mock"}}, export.Skipped...)
			return export, nil
		}
		var input struct {
			Directory string `json:"directory"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return protocol.LegacyLibrary(ctx, input.Directory)
	case "ad query":
		var input struct {
			Report bilibili.AdvertisingReport `json:"report"`
			Query  bilibili.AdvertisingQuery  `json:"query"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return bilibili.QueryAdvertising(input.Report, input.Query)
	case "method resolve":
		var input struct {
			Path      string `json:"path"`
			Direction string `json:"direction"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		message, err := protocol.MethodMessage(input.Path, input.Direction)
		return map[string]any{"messageType": message}, err
	case "grpc decode", "grpc encode":
		return grpcCommand(protocol, command, data)
	case "headers decode":
		var input struct {
			Headers  map[string][]string `json:"headers"`
			Trailers map[string][]string `json:"trailers"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return protocol.DecodeHeaders(input.Headers, input.Trailers)
	case "mock error":
		var input struct {
			Code int32 `json:"code"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		return protocol.ErrorMock(input.Code)
	case "neuron decode", "neuron query":
		var input struct {
			Body  []byte               `json:"bodyBase64"`
			Query bilibili.NeuronQuery `json:"query"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		decoder, err := bilibili.NewNeuronDecoder(schemas.Files)
		if err != nil {
			return nil, err
		}
		if command == "neuron query" {
			return decoder.QueryRecordIO(input.Body, input.Query)
		}
		return decoder.DecodeRecordIO(input.Body), nil
	case "moss decode", "moss rewrite":
		var input struct {
			Body        []byte          `json:"bodyBase64"`
			Replacement json.RawMessage `json:"replacement"`
		}
		if err := parse(data, &input); err != nil {
			return nil, err
		}
		if command == "moss decode" {
			return protocol.DecodeMoss(input.Body)
		}
		body, err := protocol.RewriteMoss(input.Body, input.Replacement)
		return map[string]any{"bodyBase64": body}, err
	default:
		return nil, errors.New("BILIBILI_COMMAND_UNKNOWN")
	}
}

func grpcCommand(protocol *bilibili.Protocol, command string, data []byte) (any, error) {
	type message struct {
		Compressed bool            `json:"compressed"`
		Message    json.RawMessage `json:"message"`
	}
	var input struct {
		Body        []byte          `json:"bodyBase64"`
		MessageType string          `json:"messageType"`
		Path        string          `json:"path"`
		Direction   string          `json:"direction"`
		Framed      *bool           `json:"framed"`
		Encoding    string          `json:"encoding"`
		Message     json.RawMessage `json:"message"`
		Messages    []message       `json:"messages"`
	}
	if err := parse(data, &input); err != nil {
		return nil, err
	}
	messageType := input.MessageType
	if input.Path != "" {
		var err error
		messageType, err = protocol.MethodMessage(input.Path, input.Direction)
		if err != nil {
			return nil, err
		}
		if input.MessageType != "" && messageType != input.MessageType {
			return nil, errors.New("BILIBILI_MESSAGE_TYPE_CONFLICT")
		}
	}
	if messageType == "" {
		return nil, errors.New("BILIBILI_MESSAGE_TYPE_REQUIRED")
	}
	if input.Framed == nil {
		return nil, errors.New("BILIBILI_FRAMED_MODE_REQUIRED")
	}
	framed := *input.Framed
	if framed {
		if err := validateGRPCEncoding(input.Encoding); err != nil {
			return nil, err
		}
	}
	if command == "grpc decode" {
		frames := []netplane.GRPCMessage{{Body: input.Body}}
		if framed {
			var err error
			frames, err = netplane.DecodeGRPC(input.Body, input.Encoding)
			if err != nil {
				return nil, err
			}
		} else if input.Encoding != "" && input.Encoding != "identity" {
			return nil, errors.New("PROTO_ENCODING_REQUIRES_FRAME")
		}
		messages := []message{}
		for _, frame := range frames {
			decoded, err := protocol.Decode(messageType, frame.Body)
			if err != nil {
				return nil, err
			}
			messages = append(messages, message{Compressed: frame.Compressed, Message: decoded})
		}
		return map[string]any{"messageType": messageType, "messages": messages, "framed": framed}, nil
	}
	if input.Messages != nil && input.Message != nil {
		return nil, errors.New("BILIBILI_MESSAGE_INPUT_CONFLICT")
	}
	messages := input.Messages
	if input.Message != nil {
		messages = []message{{Compressed: input.Encoding != "" && input.Encoding != "identity", Message: input.Message}}
	}
	if len(messages) == 0 || !framed && len(messages) != 1 {
		return nil, errors.New("BILIBILI_MESSAGE_COUNT_INVALID")
	}
	frames := []netplane.GRPCMessage{}
	for _, message := range messages {
		body, err := protocol.Encode(messageType, message.Message)
		if err != nil {
			return nil, err
		}
		if !framed && message.Compressed {
			return nil, errors.New("PROTO_ENCODING_REQUIRES_FRAME")
		}
		frames = append(frames, netplane.GRPCMessage{Compressed: message.Compressed, Body: body})
	}
	body := frames[0].Body
	var err error
	if framed {
		body, err = netplane.EncodeGRPC(frames, input.Encoding)
	} else if input.Encoding != "" && input.Encoding != "identity" {
		return nil, errors.New("PROTO_ENCODING_REQUIRES_FRAME")
	}
	return map[string]any{"bodyBase64": body, "messageType": messageType, "framed": framed}, err
}

func validateGRPCEncoding(encoding string) error {
	switch encoding {
	case "", "identity", "gzip", "deflate", "zstd":
		return nil
	default:
		return fmt.Errorf("%w: %s", netplane.ErrGRPCCompression, encoding)
	}
}
