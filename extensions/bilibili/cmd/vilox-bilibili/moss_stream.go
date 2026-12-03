package main

import (
	"context"
	"encoding/json"
	"errors"
	"io"

	"dev.vilox/engine/extensions/bilibili/internal/bilibili"
	"dev.vilox/engine/extensions/bilibili/internal/netplane"
)

// streamMoss emits each complete message without waiting for transport EOF.
// The shared reader owns framing, compression and aggregate byte budgets.
func streamMoss(ctx context.Context, input io.Reader, output io.Writer, descriptor, encoding string) error {
	if err := validateGRPCEncoding(encoding); err != nil {
		return err
	}
	schemas, err := registry(ctx, descriptor)
	if err != nil {
		return err
	}
	protocol, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		return err
	}
	reader := netplane.NewGRPCReader(input, encoding)
	encoder := json.NewEncoder(output)
	for index := 0; ; index++ {
		message, err := reader.Next()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		frame, err := protocol.DecodeMoss(message.Body)
		result := map[string]any{"index": index, "compressed": message.Compressed, "status": "decoded"}
		if err != nil {
			result["status"] = "error"
			result["error"] = &bilibili.DetailError{Code: "INVALID_PAYLOAD", Message: err.Error()}
		} else {
			result["frame"] = frame
			if frame.TypeURL != "" && frame.Decoded == nil {
				result["status"] = "partial"
				result["error"] = &bilibili.DetailError{Code: "DESCRIPTOR_REQUIRED", Message: "Unknown Any body retains its original bytes."}
			}
		}
		if err := encoder.Encode(result); err != nil {
			return err
		}
	}
}
