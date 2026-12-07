package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili"
	"dev.vilox/engine/extensions/bilibili/internal/netplane"
)

const maxInput = 64 << 20

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, input io.Reader, output, diagnostics io.Writer) int {
	flags := flag.NewFlagSet("bilibili-protocol", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	streamEncoding := flags.String("encoding", "identity", "stream transport encoding for moss stream")
	descriptor := flags.String("descriptor", "", "optional local FileDescriptorSet (.desc)")
	descriptorCommit := flags.String("commit", "", "protocol source commit for descriptor")
	flags.Usage = func() {
		fmt.Fprintln(diagnostics, "vilox bilibili-protocol <command> [options]")
		fmt.Fprintln(diagnostics, "Commands: descriptor, bsr fetch, bsr references, flow decode, flow stream, schema compile, method resolve, grpc decode, grpc encode, headers decode, neuron decode, moss decode, moss rewrite, moss stream, export curl, export grpcurl, image preview")
		flags.PrintDefaults()
	}
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		flags.Usage()
		return 0
	}
	single := len(args) >= 1 && !strings.HasPrefix(args[0], "-") && args[0] == "descriptor"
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
		if err := bilibili.ServeFlowStreamCLI(context.Background(), input, output, *descriptor); err != nil {
			fmt.Fprintln(diagnostics, err)
			return 65
		}
		return 0
	}
	if command == "moss stream" {
		if err := bilibili.StreamMossCLI(context.Background(), input, output, *descriptor, *streamEncoding); err != nil {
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
	result, err := bilibili.ExecuteProtocolCLI(context.Background(), command, data, *descriptor)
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
	return 0
}
