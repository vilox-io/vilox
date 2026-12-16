package extensions

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"

	"github.com/vilox-io/vilox/engine/contracts"
)

// Decode executes one explicitly declared contribution. The selected registry
// version and the package lease cover the entire process lifetime.
// This is a local subprocess boundary, not an OS sandbox.
func (m Manager) Decode(ctx context.Context, id, version, decoderID string, input, configuration []byte) (Installed, map[string]any, error) {
	var p Installed
	var release func()
	var err error
	if version != "" {
		p, release, err = m.acquireVersion(id, version, false)
	} else {
		p, release, err = m.Acquire(id)
	}
	if err != nil {
		return Installed{}, nil, err
	}
	defer release()
	var selected *Decoder
	for _, decoder := range p.Decoders {
		if decoder.ID == decoderID {
			selected = &decoder
			break
		}
	}
	if selected == nil {
		return p, nil, errors.New("PLUGIN_DECODER_NOT_DECLARED")
	}
	input, err = materializeDecoderContext(p, *selected, input, configuration)
	if err != nil {
		return p, nil, err
	}
	if len(input) > contracts.RPCRequestBytes {
		return p, nil, errors.New("PLUGIN_DECODER_INPUT_TOO_LARGE")
	}
	schema, err := readDecoderSchema(p, selected.SchemaPath, "PLUGIN_DECODER_SCHEMA_INVALID", "PLUGIN_DECODER_SCHEMA_INVALID")
	if err != nil {
		return p, nil, err
	}
	stdout, err := m.execute(ctx, p, strings.Fields(selected.Command), input, processCodes{
		outputTooLarge:  "PLUGIN_DECODER_OUTPUT_TOO_LARGE",
		stderrTruncated: "PLUGIN_DECODER_STDERR_TRUNCATED",
		cancelled:       "PLUGIN_DECODER_CANCELLED",
		deadline:        "PLUGIN_DECODER_DEADLINE_EXCEEDED",
		failed:          "PLUGIN_DECODER_EXECUTION_FAILED",
	})
	if err != nil {
		return p, nil, err
	}
	var output map[string]any
	decoder := json.NewDecoder(bytes.NewReader(stdout))
	decoder.UseNumber()
	if err := decoder.Decode(&output); err != nil || output == nil || decoder.Decode(new(any)) != io.EOF {
		return p, nil, errors.New("PLUGIN_DECODER_OUTPUT_INVALID")
	}
	if err := contracts.ValidateJSONSchema(schema, output); err != nil {
		return p, nil, errors.New("PLUGIN_DECODER_OUTPUT_SCHEMA_MISMATCH")
	}
	return p, output, nil
}

type decoderBuffer struct {
	buffer   bytes.Buffer
	limit    int
	cancel   context.CancelFunc
	exceeded bool
}

func (b *decoderBuffer) Write(data []byte) (int, error) {
	if len(data) > b.limit-b.buffer.Len() {
		n, _ := b.buffer.Write(data[:b.limit-b.buffer.Len()])
		b.exceeded = true
		b.cancel()
		return n, errors.New("PLUGIN_DECODER_OUTPUT_TOO_LARGE")
	}
	return b.buffer.Write(data)
}

func (b *decoderBuffer) Bytes() []byte { return b.buffer.Bytes() }
