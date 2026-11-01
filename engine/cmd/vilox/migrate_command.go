package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"dev.vilox/engine/internal/cli/gradationair"
)

func migrateCommand(args []string, output string) int {
	if len(args) == 0 || args[0] != "gradation-air" {
		fmt.Fprintln(os.Stderr, "vilox migrate gradation-air FILE.py... --output NEW_DIRECTORY [--platform android|ios|harmony] [--data FINAL_JSON_DIRECTORY]")
		return 64
	}
	options := gradationair.Options{Destination: output}
	for i := 1; i < len(args); i++ {
		key, value, assigned := strings.Cut(args[i], "=")
		if !strings.HasPrefix(key, "-") {
			options.Sources = append(options.Sources, args[i])
			continue
		}
		if key != "--platform" && key != "--data" {
			fmt.Fprintln(os.Stderr, "unknown migration option:", key)
			return 64
		}
		if !assigned {
			i++
			if i == len(args) {
				return 64
			}
			value = args[i]
		}
		if value == "" {
			return 64
		}
		if key == "--platform" {
			if options.Platform != "" {
				return 64
			}
			options.Platform = value
		} else {
			if options.DataDirectory != "" {
				return 64
			}
			options.DataDirectory = value
		}
	}
	if len(options.Sources) == 0 || output == "" {
		fmt.Fprintln(os.Stderr, "migration requires FILE.py and --output NEW_DIRECTORY")
		return 64
	}
	if options.Platform != "" && options.Platform != "android" && options.Platform != "ios" && options.Platform != "harmony" {
		fmt.Fprintln(os.Stderr, "--platform must be android, ios or harmony")
		return 64
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	result, err := gradationair.Convert(ctx, options)
	if err != nil {
		writeCLIError(os.Stderr, err)
		if ctx.Err() != nil {
			return 130
		}
		if errors.Is(err, gradationair.ErrPythonRequired) {
			return 69
		}
		return 65
	}
	if json.NewEncoder(os.Stdout).Encode(result) != nil {
		return 74
	}
	if result.ReviewRequired {
		return 65
	}
	return 0
}
