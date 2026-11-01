package extensions

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"

	"dev.vilox/engine/internal/contracts"
)

// ValidateDecoderContext validates a prospective immutable asset using the
// exact installed contribution. Storage ownership, hashes and workspace
// authorization remain with the caller; execution validates again under lease.
func (m Manager) ValidateDecoderContext(id, version, decoderID string, configuration []byte) (Installed, error) {
	m.Kind = "cli"
	plugin, release, err := m.Acquire(id, version)
	if err != nil {
		return plugin, err
	}
	defer release()
	for _, decoder := range plugin.Decoders {
		if decoder.ID == decoderID {
			return plugin, validateDecoderContext(plugin, decoder, configuration)
		}
	}
	return plugin, errors.New("PLUGIN_DECODER_NOT_DECLARED")
}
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
	root, err := os.OpenRoot(plugin.Directory)
	if err != nil {
		return errors.New("PLUGIN_DECODER_CONTEXT_SCHEMA_UNAVAILABLE")
	}
	defer root.Close()
	file, err := root.Open(decoder.ContextSchemaPath)
	if err != nil {
		return errors.New("PLUGIN_DECODER_CONTEXT_SCHEMA_UNAVAILABLE")
	}
	raw, readErr := io.ReadAll(io.LimitReader(file, 1<<20+1))
	err = errors.Join(readErr, file.Close())
	var schema map[string]any
	if err != nil || len(raw) > 1<<20 || json.Unmarshal(raw, &schema) != nil || schema == nil {
		return errors.New("PLUGIN_DECODER_CONTEXT_SCHEMA_INVALID")
	}
	if contracts.ValidateJSONSchema(schema, value) != nil {
		return errors.New("PLUGIN_DECODER_CONTEXT_SCHEMA_MISMATCH")
	}
	return nil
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
