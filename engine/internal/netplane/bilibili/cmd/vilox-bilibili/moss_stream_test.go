package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/netplane/bilibili"
)

func TestMossStreamPublishesBeforeEOFAndAcrossSingleByteChunks(t *testing.T) {
	schemas, err := registry(context.Background(), "")
	if err != nil {
		t.Fatal(err)
	}
	protocol, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	payload, err := protocol.Encode("bilibili.broadcast.v1.BroadcastFrame", json.RawMessage(`{"target_path":"/fixture.Service/Watch"}`))
	if err != nil {
		t.Fatal(err)
	}
	frame, err := netplane.EncodeGRPC([]netplane.GRPCMessage{{Compressed: true, Body: payload}}, "zstd")
	if err != nil {
		t.Fatal(err)
	}
	input, writer := io.Pipe()
	output, reader := io.Pipe()
	defer input.Close()
	defer output.Close()
	done := make(chan error, 1)
	go func() { done <- streamMoss(context.Background(), input, reader, "", "zstd"); reader.Close() }()
	lines := make(chan string, 2)
	go func() {
		scanner := bufio.NewScanner(output)
		for scanner.Scan() {
			lines <- scanner.Text()
		}
		close(lines)
	}()
	for _, b := range frame {
		if _, err := writer.Write([]byte{b}); err != nil {
			t.Fatal(err)
		}
	}
	select {
	case line := <-lines:
		if !strings.Contains(line, "/fixture.Service/Watch") || !strings.Contains(line, `"compressed":true`) {
			t.Fatal(line)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("stream waited for EOF")
	}
	if _, err := writer.Write(frame); err != nil {
		t.Fatal(err)
	}
	writer.Close()
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	line := <-lines
	if !strings.Contains(line, `"index":1`) {
		t.Fatal(line)
	}
}

func TestMossStreamRejectsUnknownExplicitEncodingBeforeEmptyStream(t *testing.T) {
	if err := streamMoss(context.Background(), strings.NewReader(""), io.Discard, "", "snappy"); !errors.Is(err, netplane.ErrGRPCCompression) {
		t.Fatal(err)
	}
}
