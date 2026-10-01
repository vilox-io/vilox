package main

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"os"
	"strconv"
	"syscall"
)

const transferChunkBytes = 65536

type pullBegin struct {
	Protocol     int    `json:"protocol"`
	Operation    string `json:"operation"`
	Path         string `json:"path"`
	Phase        string `json:"phase"`
	FileIdentity string `json:"fileIdentity"`
	ObservedSize string `json:"observedSize"`
	ChunkBytes   int    `json:"chunkBytes"`
	Atomic       bool   `json:"atomic"`
}
type pullChunk struct {
	Protocol  int    `json:"protocol"`
	Operation string `json:"operation"`
	Phase     string `json:"phase"`
	Offset    string `json:"offset"`
	Data      string `json:"data"`
}
type pullEnd struct {
	Protocol          int    `json:"protocol"`
	Operation         string `json:"operation"`
	Path              string `json:"path"`
	Phase             string `json:"phase"`
	FileIdentity      string `json:"fileIdentity"`
	Bytes             string `json:"bytes"`
	SHA256            string `json:"sha256"`
	ObservedSize      string `json:"observedSize"`
	ChangedDuringRead bool   `json:"changedDuringRead"`
	Atomic            bool   `json:"atomic"`
	Completed         bool   `json:"completed"`
	Truncated         bool   `json:"truncated"`
}

type completeFrameWriter struct{ io.Writer }

func (w completeFrameWriter) Write(data []byte) (int, error) {
	n, err := w.Writer.Write(data)
	if n != len(data) && err == nil {
		err = io.ErrShortWrite
	}
	return n, err
}

// The receiver stages chunks privately and accepts only a complete terminal
// receipt plus successful process exit. A partial stream is never a file result.
// Descriptor identity does not imply an immutable or atomic filesystem snapshot.
func pull(root *os.Root, r request, output io.Writer) error {
	if err := r.validate(); err != nil {
		return err
	}
	if r.Operation != "pull" {
		return fmt.Errorf("only pull can enter the streaming read path")
	}
	file, err := root.OpenFile(r.Path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return err
	}
	defer file.Close()
	before, err := file.Stat()
	if err != nil {
		return err
	}
	if !before.Mode().IsRegular() || before.Size() < 0 || fileIdentity(before) == "" {
		return fmt.Errorf("transfer requires an identified regular file")
	}
	encoder := json.NewEncoder(completeFrameWriter{output})
	identity, size := fileIdentity(before), strconv.FormatInt(before.Size(), 10)
	if err := encoder.Encode(pullBegin{1, "pull", r.Path, "begin", identity, size, transferChunkBytes, false}); err != nil {
		return err
	}
	buffer, sum := make([]byte, transferChunkBytes), sha256.New()
	var total int64
	for {
		n, readErr := file.Read(buffer)
		if n > 0 {
			if total > math.MaxInt64-int64(n) {
				return fmt.Errorf("transfer byte count overflow")
			}
			if err := encoder.Encode(pullChunk{1, "pull", "chunk", strconv.FormatInt(total, 10), base64.StdEncoding.EncodeToString(buffer[:n])}); err != nil {
				return err
			}
			_, _ = sum.Write(buffer[:n])
			total += int64(n)
		}
		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			return readErr
		}
		if n == 0 {
			return io.ErrNoProgress
		}
	}
	after, err := file.Stat()
	if err != nil {
		return err
	}
	changed := before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) || total != before.Size()
	return encoder.Encode(pullEnd{1, "pull", r.Path, "end", identity, strconv.FormatInt(total, 10), hex.EncodeToString(sum.Sum(nil)), size, changed, false, true, false})
}
