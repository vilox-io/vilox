package extensions

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"

	"github.com/vilox-io/vilox/engine/contracts"
)

func validateDecoderContext(plugin Installed, decoder Decoder, configuration []byte) error {
	if decoder.ContextSchemaPath == "" {
		return errors.New("PLUGIN_DECODER_CONTEXT_NOT_DECLARED")
	}
	if len(configuration) > contracts.RPCRequestBytes {
		return errors.New("PLUGIN_DECODER_CONTEXT_TOO_LARGE")
	}
	var value map[string]any
	input := json.NewDecoder(bytes.NewReader(configuration))
	input.UseNumber()
	if input.Decode(&value) != nil || value == nil || input.Decode(new(any)) != io.EOF {
		return errors.New("PLUGIN_DECODER_CONTEXT_INVALID")
	}
	schema, err := readDecoderSchema(plugin, decoder.ContextSchemaPath, "PLUGIN_DECODER_CONTEXT_SCHEMA_UNAVAILABLE", "PLUGIN_DECODER_CONTEXT_SCHEMA_INVALID")
	if err != nil {
		return err
	}
	if contracts.ValidateJSONSchema(schema, value) != nil {
		return errors.New("PLUGIN_DECODER_CONTEXT_SCHEMA_MISMATCH")
	}
	return nil
}

// readDecoderSchema loads one declared schema from the installed package. The
// caller names the failure because command and context schemas report distinct
// public codes for the same read.
func readDecoderSchema(plugin Installed, path, unavailable, invalid string) (map[string]any, error) {
	root, err := os.OpenRoot(plugin.Directory)
	if err != nil {
		return nil, errors.New(unavailable)
	}
	defer root.Close()
	file, err := root.Open(path)
	if err != nil {
		return nil, errors.New(unavailable)
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, 1<<20+1))
	err = errors.Join(readErr, file.Close())
	var schema map[string]any
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &schema) != nil || schema == nil {
		return nil, errors.New(invalid)
	}
	return schema, nil
}

func materializeDecoderContext(plugin Installed, decoder Decoder, input, configuration []byte) ([]byte, error) {
	var envelope map[string]json.RawMessage
	d := json.NewDecoder(bytes.NewReader(input))
	if d.Decode(&envelope) != nil || envelope == nil || d.Decode(new(any)) != io.EOF {
		return nil, errors.New("PLUGIN_DECODER_INPUT_INVALID")
	}
	if _, exists := envelope["context"]; exists {
		return nil, errors.New("PLUGIN_DECODER_CONTEXT_OVERRIDE_FORBIDDEN")
	}
	if len(configuration) == 0 {
		return input, nil
	}
	if err := validateDecoderContext(plugin, decoder, configuration); err != nil {
		return nil, err
	}
	envelope["context"] = json.RawMessage(configuration)
	return json.Marshal(envelope)
}
