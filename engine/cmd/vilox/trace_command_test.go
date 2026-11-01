package main

import (
	"archive/zip"
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestTraceArchiveRejectsEscapingPathsBeforeWritingOutsideArtifact(t *testing.T) {
	root := t.TempDir()
	archive := filepath.Join(root, "input.zip")
	file, err := os.Create(archive)
	if err != nil {
		t.Fatal(err)
	}
	writer := zip.NewWriter(file)
	entry, err := writer.Create("../escaped.html")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := entry.Write([]byte("not a report")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	if err := file.Close(); err != nil {
		t.Fatal(err)
	}
	target := filepath.Join(root, "output")
	if err := os.Mkdir(target, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := extractTrace(context.Background(), archive, target); err == nil {
		t.Fatal("trace extraction accepted path traversal")
	}
	if _, err := os.Stat(filepath.Join(root, "escaped.html")); !os.IsNotExist(err) {
		t.Fatal("trace escaped artifact directory", err)
	}
}
