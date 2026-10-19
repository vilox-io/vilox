package main

import (
	"dev.vilox/engine/internal/client"
	"dev.vilox/engine/internal/privacy"
	"os"
	"testing"
)

func TestRawExportCLIRejectsNonTTYBeforeAnyRPC(t *testing.T) {
	root := t.TempDir()
	keys, err := privacy.NewTestKeys(root)
	if err != nil {
		t.Fatal(err)
	}
	if err = keys.Set("client/"+client.ClientID(root, "cli"), []byte("unused-test-token")); err != nil {
		t.Fatal(err)
	}
	reader, writer, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	writer.Close()
	defer reader.Close()
	oldArgs, oldStdin := os.Args, os.Stdin
	defer func() { os.Args, os.Stdin = oldArgs, oldStdin }()
	os.Stdin = reader
	os.Args = []string{"vilox", "--test-provider", "--state", root, "--workspace", "w", "export", "run", "full", "ev_one"}
	if code := run(); code != 77 {
		t.Fatalf("raw non-TTY command should reject before missing socket: %d", code)
	}
	os.Args = []string{"vilox", "--test-provider", "--state", root, "--workspace", "w", "rpc", "report.export", `{"runId":"run","profile":"full","rawExportPlanId":"old"}`}
	if code := run(); code != 64 {
		t.Fatalf("generic rpc bypassed concrete raw-object confirmation: %d", code)
	}
}
