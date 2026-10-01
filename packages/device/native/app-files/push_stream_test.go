package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

func streamPushRequest(data []byte) request {
	sum := sha256.Sum256(data)
	return request{Operation: "push-stream", Path: "uploaded.bin", SourceID: "source_0123456789abcdef0123456789abcdef", TransferID: "fedcba9876543210fedcba9876543210", Bytes: fmtByteCount(len(data)), SHA256: hex.EncodeToString(sum[:]), Mode: "create", Publication: "atomic", TimeoutMs: 5000}
}

func fmtByteCount(n int) string {
	return strconv.Itoa(n)
}

func TestStreamPushVerifiedContent(t *testing.T) {
	for _, data := range [][]byte{{}, bytes.Repeat([]byte{0, 255, 13, 10, 65}, 300000)} {
		t.Run(fmtByteCount(len(data)), func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			r := streamPushRequest(data)
			info, _ := root.Stat(".")
			r.ParentID = fileIdentity(info)
			p, err := preparePush(root, r)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			p.stream = bytes.NewReader(data)
			var out bytes.Buffer
			if err = push(p, r, &out); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dir, r.Path))
			if err != nil || !bytes.Equal(got, data) {
				t.Fatalf("wrong published content: %v", err)
			}
			if !bytes.Contains(out.Bytes(), []byte(`"operation":"push-stream"`)) {
				t.Fatal("missing explicit stream receipt")
			}
		})
	}
}

func TestStreamPushRejectsIncompleteOrWrongContent(t *testing.T) {
	for _, data := range [][]byte{[]byte("sho"), []byte("wrong"), []byte("shortextra")} {
		t.Run(string(data), func(t *testing.T) {
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			r := streamPushRequest([]byte("short"))
			info, _ := root.Stat(".")
			r.ParentID = fileIdentity(info)
			p, err := preparePush(root, r)
			if err != nil {
				t.Fatal(err)
			}
			defer p.close()
			p.stream = bytes.NewReader(data)
			if push(p, r, &bytes.Buffer{}) == nil {
				t.Fatal("invalid input accepted")
			}
			if _, err = root.Lstat(r.Path); !os.IsNotExist(err) {
				t.Fatal("invalid source published")
			}
			if _, err = root.Lstat(p.journal); err != nil {
				t.Fatal("unknown transfer journal discarded")
			}
		})
	}
}

func TestStreamPushCanonicalAdmission(t *testing.T) {
	r := streamPushRequest([]byte("x"))
	if !r.isMutation() {
		t.Fatal("stream upload must hold mutation gate")
	}
	r.SourcePath = "another-file"
	if r.validate() == nil {
		t.Fatal("mixed source modes accepted")
	}
	r.SourcePath, r.SourceID = "", "source_bad"
	if r.validate() == nil {
		t.Fatal("unbound source accepted")
	}
}

func TestStreamCleanupPreservesPublishedDestinationAndOriginalBinding(t *testing.T) {
	for _, publication := range []string{"atomic", "direct"} {
		for _, mode := range []string{"create", "replace"} {
			t.Run(publication+"-"+mode, func(t *testing.T) {
				dir := t.TempDir()
				data := bytes.Repeat([]byte{0, 255, 10}, 50000)
				r := streamPushRequest(data)
				r.Mode, r.Publication = mode, publication
				if mode == "replace" {
					if err := os.WriteFile(filepath.Join(dir, r.Path), []byte("original"), 0600); err != nil {
						t.Fatal(err)
					}
				}
				root, err := os.OpenRoot(dir)
				if err != nil {
					t.Fatal(err)
				}
				defer root.Close()
				info, _ := root.Stat(".")
				r.ParentID = fileIdentity(info)
				p, err := preparePush(root, r)
				if err != nil {
					t.Fatal(err)
				}
				p.stream = bytes.NewReader(data)
				if err = push(p, r, &bytes.Buffer{}); err != nil {
					t.Fatal(err)
				}
				p.close()
				r.Operation = "push-cleanup"
				foreign := r
				foreign.SourceID = "source_11111111111111111111111111111111"
				if _, err = preparePushCleanup(root, foreign); err == nil {
					t.Fatal("foreign source cleanup admitted")
				}
				for attempt := 0; attempt < 2; attempt++ {
					cleanup, err := preparePushCleanup(root, r)
					if err != nil {
						t.Fatal(err)
					}
					if err = cleanupPush(cleanup); err != nil {
						t.Fatal(err)
					}
					cleanup.plan.close()
				}
				got, err := os.ReadFile(filepath.Join(dir, r.Path))
				if err != nil || !bytes.Equal(got, data) {
					t.Fatal("cleanup altered destination", err)
				}
				for _, name := range []string{p.temporary, p.journal} {
					if _, err = root.Lstat(name); !os.IsNotExist(err) {
						t.Fatal("cleanup retained artifact", name, err)
					}
				}
			})
		}
	}
}

func TestStreamCleanupUnknownRemovesOnlyBoundArtifacts(t *testing.T) {
	dir := t.TempDir()
	root, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	r := streamPushRequest([]byte("expected"))
	info, _ := root.Stat(".")
	r.ParentID = fileIdentity(info)
	p, err := preparePush(root, r)
	if err != nil {
		t.Fatal(err)
	}
	p.stream = bytes.NewReader([]byte("wrong"))
	if push(p, r, &bytes.Buffer{}) == nil {
		t.Fatal("invalid transfer completed")
	}
	p.close()
	r.Operation = "push-cleanup"
	cleanup, err := preparePushCleanup(root, r)
	if err != nil {
		t.Fatal(err)
	}
	defer cleanup.plan.close()
	if err = cleanupPush(cleanup); err != nil {
		t.Fatal(err)
	}
	if _, err = root.Lstat(r.Path); !os.IsNotExist(err) {
		t.Fatal("unknown cleanup published destination")
	}
	if err = os.WriteFile(filepath.Join(dir, p.temporary), []byte("unbound"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = preparePushCleanup(root, r); err == nil {
		t.Fatal("unbound part cleanup admitted")
	}
}

func TestPushCleanupJournalDoesNotRepairAmbiguousEncoding(t *testing.T) {
	for _, raw := range [][]byte{
		[]byte(`{"protocol":1,"path":"x","path":"y"}`),
		[]byte(`{"protocol":1,"path":"\ud800"}`),
		[]byte(`{"protocol":1,"unknown":"field"}`),
		append([]byte(`{"protocol":1,"path":"`), 255, '"', '}'),
	} {
		if _, err := decodePushJournal(raw); err == nil {
			t.Fatal("ambiguous journal admitted", string(raw))
		}
	}
}
