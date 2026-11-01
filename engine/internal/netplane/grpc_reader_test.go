package netplane

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"reflect"
	"strings"
	"testing"
)

func TestGRPCReaderDeliversBeforeEOFAndPreservesChunkBoundaries(t *testing.T) {
	for _, encoding := range []string{"gzip", "deflate", "zstd"} {
		t.Run(encoding, func(t *testing.T) {
			messages := []GRPCMessage{{Body: []byte("first")}, {Compressed: true, Body: []byte("second")}, {Body: []byte{}}}
			wire, err := EncodeGRPC(messages, encoding)
			if err != nil {
				t.Fatal(err)
			}
			source, writer := io.Pipe()
			t.Cleanup(func() { _ = source.Close(); _ = writer.Close() })
			continueStream := make(chan struct{})
			written := make(chan error, 1)
			go func() {
				for i, value := range wire {
					if i == len(messages[0].Body)+5 {
						<-continueStream
					}
					if _, err := writer.Write([]byte{value}); err != nil {
						written <- err
						return
					}
				}
				written <- writer.Close()
			}()
			reader := NewGRPCReader(source, encoding)
			first, err := reader.Next()
			if err != nil || !reflect.DeepEqual(first, messages[0]) {
				t.Fatal(first, err)
			}
			// The producer still owns an open stream and has not sent frame 2.
			close(continueStream)
			for _, want := range messages[1:] {
				got, err := reader.Next()
				if err != nil || !reflect.DeepEqual(got, want) {
					t.Fatal(got, want, err)
				}
			}
			if _, err := reader.Next(); err != io.EOF {
				t.Fatal(err)
			}
			if err := <-written; err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestGRPCReaderRejectsPartialFramesAndRetainsTerminalError(t *testing.T) {
	for name, wire := range map[string][]byte{
		"short header":    {0, 0, 0, 0},
		"short body":      {0, 0, 0, 0, 2, 1},
		"bad flag":        {2, 0, 0, 0, 0},
		"huge frame":      {0, 255, 255, 255, 255},
		"bad compression": {1, 0, 0, 0, 2, 1, 2},
	} {
		t.Run(name, func(t *testing.T) {
			reader := NewGRPCReader(bytes.NewReader(wire), "gzip")
			_, err := reader.Next()
			if err == nil || err == io.EOF {
				t.Fatal("malformed frame accepted", err)
			}
			if _, again := reader.Next(); again != err {
				t.Fatal("reader consumed after terminal error", again, err)
			}
		})
	}
	reader := NewGRPCReader(strings.NewReader(""), "identity")
	if _, err := reader.Next(); err != io.EOF {
		t.Fatal(err)
	}
	if _, err := reader.Next(); err != io.EOF {
		t.Fatal(err)
	}
}

func TestGRPCReaderCallerCloseInterruptsPendingFrame(t *testing.T) {
	source, writer := io.Pipe()
	t.Cleanup(func() { _ = source.Close(); _ = writer.Close() })
	reader := NewGRPCReader(source, "identity")
	result := make(chan error, 1)
	go func() { _, err := reader.Next(); result <- err }()
	// Write only part of a payload. ReadFull has consumed the header and is
	// blocked on its remaining bytes when the caller closes the transport.
	if _, err := writer.Write([]byte{0, 0, 0, 0, 3, 1}); err != nil {
		t.Fatal(err)
	}
	cancelled := errors.New("transport cancelled")
	if err := writer.CloseWithError(cancelled); err != nil {
		t.Fatal(err)
	}
	if err := <-result; !errors.Is(err, cancelled) {
		t.Fatal(err)
	}
}

func TestGRPCReaderBoundsWireAndDecodedAcrossMessages(t *testing.T) {
	body := bytes.Repeat([]byte("x"), maxCapturedBody/2+1)
	wire, err := EncodeUnary(body, "gzip")
	if err != nil {
		t.Fatal(err)
	}
	reader := NewGRPCReader(io.MultiReader(bytes.NewReader(wire), bytes.NewReader(wire)), "gzip")
	if _, err := reader.Next(); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Next(); !errors.Is(err, errGRPCSize) {
		t.Fatal(err)
	}
	// Reject the second wire length before allocating or reading its payload.
	header := []byte{0, 0, 0, 0, 0}
	binary.BigEndian.PutUint32(header[1:], maxCapturedBody-5)
	reader = NewGRPCReader(io.MultiReader(bytes.NewReader(header), io.LimitReader(zeroReader{}, maxCapturedBody-5), bytes.NewReader([]byte{0, 0, 0, 0, 0})), "identity")
	if _, err := reader.Next(); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.Next(); !errors.Is(err, errGRPCSize) {
		t.Fatal(err)
	}
}

type zeroReader struct{}

func (zeroReader) Read(body []byte) (int, error) { clear(body); return len(body), nil }
