package main

import (
	"crypto/sha256"
	"encoding/hex"
	"io"
	"net/http"
	"strconv"
)

const networkBodyBytes = 3 * 1024 * 1024

func asciiBodyFixture(w http.ResponseWriter, _ *http.Request) {
	serveBodyFixture(w, "ascii", []byte("0123456789abcdef\n"), "text/plain; charset=utf-8")
}

func binaryBodyFixture(w http.ResponseWriter, _ *http.Request) {
	var pattern [256]byte
	for i := range pattern {
		pattern[i] = byte(i)
	}
	serveBodyFixture(w, "binary", pattern[:], "application/octet-stream")
}

func serveBodyFixture(w http.ResponseWriter, name string, pattern []byte, contentType string) {
	hash := sha256.New()
	if err := writeBodyFixture(hash, pattern); err != nil {
		http.Error(w, "body digest failed", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", contentType)
	w.Header().Set("X-Lab-Body-Length", strconv.Itoa(networkBodyBytes))
	if name == "ascii" {
		w.Header().Set("Content-Length", strconv.Itoa(networkBodyBytes))
	}
	w.Header().Set("X-Lab-Body-Pattern", name)
	w.Header().Set("X-Lab-Body-SHA256", hex.EncodeToString(hash.Sum(nil)))
	w.WriteHeader(http.StatusOK)
	if name == "binary" {
		// A real chunked HTTP/1 response exercises the capture stream owner.
		if err := http.NewResponseController(w).Flush(); err != nil {
			panic(http.ErrAbortHandler)
		}
	}
	if err := writeBodyFixture(w, pattern); err != nil {
		// A partial body must end as a failed transport, never a clean chunked EOF.
		panic(http.ErrAbortHandler)
	}
}

// Offset belongs to the entire response, including across block boundaries.
// Both samples are generated in bounded space and have no backing fixture file.
func writeBodyFixture(w io.Writer, pattern []byte) error {
	var block [32 * 1024]byte
	for offset := 0; offset < networkBodyBytes; {
		count := min(len(block), networkBodyBytes-offset)
		for i := range block[:count] {
			block[i] = pattern[(offset+i)%len(pattern)]
		}
		n, err := w.Write(block[:count])
		if err != nil {
			return err
		}
		if n != count {
			return io.ErrShortWrite
		}
		offset += count
	}
	return nil
}
