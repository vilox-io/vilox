package main

import (
	"context"
	"encoding/json"
	"io"

	productcli "dev.vilox/engine/internal/cli"
)

// Emit the complete diagnostic before returning an RPC failure. A failure on
// one device must not hide facts already read from the Engine or another one.
func doctorCommand(ctx context.Context, c productcli.Caller, workspace string, output, diagnostic io.Writer) int {
	result, err := productcli.Diagnose(ctx, c, workspace)
	if json.NewEncoder(output).Encode(result) != nil {
		return 74
	}
	if err != nil {
		writeCLIError(diagnostic, err)
		return cliErrorExit(err)
	}
	return 0
}
