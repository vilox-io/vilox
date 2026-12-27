package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"time"

	"github.com/vilox-io/vilox-device/errs"
	"github.com/vilox-io/vilox/engine/internal/client"
	"github.com/vilox-io/vilox/engine/internal/rundir"
)

var errRunResponseInvalid = errors.New("RUN_RESPONSE_INVALID")

func runFinished(raw json.RawMessage) bool {
	var payload struct {
		Run struct {
			Status string `json:"status"`
		} `json:"run"`
	}
	return json.Unmarshal(raw, &payload) == nil && rundir.Terminal(payload.Run.Status)
}

func waitForRun(ctx context.Context, c *client.Client, workspace string, result json.RawMessage) (json.RawMessage, string, error) {
	var started struct {
		RunID string `json:"runId"`
	}
	if json.Unmarshal(result, &started) != nil || started.RunID == "" {
		return result, "", errRunResponseInvalid
	}
	for {
		if err := ctx.Err(); err != nil {
			return result, started.RunID, err
		}
		next, err := c.Call(ctx, "run.get", workspace, map[string]any{"runId": started.RunID})
		if err != nil {
			return result, started.RunID, err
		}
		result = next
		if runFinished(result) {
			return result, started.RunID, nil
		}
		timer := time.NewTimer(200 * time.Millisecond)
		select {
		case <-ctx.Done():
			timer.Stop()
			return result, started.RunID, ctx.Err()
		case <-timer.C:
		}
	}
}

func writeRunWaitError(output io.Writer, runID string, result json.RawMessage, err error) {
	code := errs.CodeOf(err)
	if code == "" {
		code = "OPERATION_FAILED"
	}
	response := map[string]any{"error": map[string]string{"code": code, "message": err.Error()}}
	if runID != "" {
		response["runId"] = runID
		response["lastObservedRun"] = result
	}
	_ = json.NewEncoder(output).Encode(response)
}
