package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili"
)

const maxInput = 64 << 20

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, input io.Reader, output, diagnostics io.Writer) int {
	flags := flag.NewFlagSet("bilibili-ad", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	flags.Usage = func() {
		fmt.Fprintln(diagnostics, "vilox bilibili-ad <command> [options]")
		fmt.Fprintln(diagnostics, "Commands: ad correlate, ad query, wise audit")
	}
	if len(args) == 1 && (args[0] == "help" || args[0] == "--help" || args[0] == "-h") {
		flags.Usage()
		return 0
	}
	if len(args) < 2 {
		flags.Usage()
		return 64
	}
	if strings.HasPrefix(args[0], "-") || strings.HasPrefix(args[1], "-") {
		flags.Usage()
		return 64
	}
	command, rest := strings.Join(args[:2], " "), args[2:]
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
	data, err := io.ReadAll(io.LimitReader(input, maxInput+1))
	if err != nil || len(data) > maxInput {
		fmt.Fprintln(diagnostics, "BILIBILI_INPUT_TOO_LARGE_OR_UNREADABLE")
		return 65
	}
	result, err := bilibili.ExecuteAdCLI(command, data)
	if err != nil {
		fmt.Fprintln(diagnostics, err)
		return 65
	}
	if err := json.NewEncoder(output).Encode(result); err != nil {
		fmt.Fprintln(diagnostics, err)
		return 74
	}
	if command == "wise audit" {
		if audit, ok := result.(bilibili.WiseAuditResult); ok && !audit.OriginalAssertionsSatisfiedInThisWindow {
			return 65
		}
	}
	return 0
}
