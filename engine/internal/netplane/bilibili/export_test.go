package bilibili_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/netplane/bilibili"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

func TestCommandExportPreservesBinaryAndQuotesWithoutExecution(t *testing.T) {
	protocol, _ := businessProtocol(t)
	original := []byte{0, 1, 2, 255}
	result, err := protocol.ExportCommand("curl", bilibili.ExportInput{Flow: contracts.Flow{Method: "POST", URL: "https://fixture.invalid/path?q=$HOME", RequestHeaders: map[string]string{"x-value": "quote'$(false)", "content-length": "4", "x-empty": "", "grpc-encoding": "zstd"}}, Body: original})
	if err != nil || !strings.Contains(result.Command, "'\"'\"'") || strings.Contains(result.Command, "content-length") || len(result.Files) != 1 || result.Files[0].Body[3] != 255 || !strings.Contains(result.Command, "--globoff") || !strings.Contains(result.Command, "x-empty;") || !strings.Contains(result.Command, "grpc-encoding: zstd") {
		t.Fatal(result, err)
	}
	descriptor, err := bilibili.CompileBapis(context.Background(), bilibili.BapisInput{Repository: "../../../..", Directory: "engine/internal/netplane/bilibili/schemas", Reference: "HEAD", Roots: []string{"bilibili/broadcast/v1/broadcast.proto"}})
	if err != nil {
		t.Fatal(err)
	}
	request, err := protocol.Encode("bilibili.broadcast.v1.BroadcastFrame", []byte(`{"target_path":"/fixture"}`))
	if err != nil {
		t.Fatal(err)
	}
	framed, err := netplane.EncodeUnary(request, "zstd")
	if err != nil {
		t.Fatal(err)
	}
	result, err = protocol.ExportCommand("grpcurl", bilibili.ExportInput{Flow: contracts.Flow{Method: "POST", URL: "http://127.0.0.1:12345/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", RequestHeaders: map[string]string{"grpc-encoding": "zstd"}}, Body: framed, Descriptor: descriptor.Descriptor})
	if err != nil || !strings.Contains(result.Command, "-plaintext") || !strings.Contains(result.Command, "BroadcastTunnel/CreateTunnel") || len(result.Files) != 2 || !strings.Contains(string(result.Files[1].Body), "target_path") {
		t.Fatal(result, err)
	}
	twice := append(append([]byte{}, framed...), framed...)
	if _, err := protocol.ExportCommand("grpcurl", bilibili.ExportInput{Flow: contracts.Flow{Method: "POST", URL: "https://fixture.invalid/bilibili.broadcast.v1.BroadcastTunnel/CreateTunnel", RequestHeaders: map[string]string{"grpc-encoding": "zstd"}}, Body: twice, Descriptor: descriptor.Descriptor}); err == nil {
		t.Fatal("unary export accepted multiple messages")
	}
}
func TestAVIFPreviewRetainsOriginalBytesAndVisibleDecoderFailure(t *testing.T) {
	// Container recognition does not claim the browser decoded this fixture.
	body := []byte{0, 0, 0, 24, 'f', 't', 'y', 'p', 'a', 'v', 'i', 'f', 0, 0, 0, 0, 'a', 'v', 'i', 'f', 0, 0, 0, 0}
	result, err := bilibili.AVIFPreview(body)
	if err != nil || len(result.Files) != 1 || !strings.Contains(string(result.Files[0].Body), base64.StdEncoding.EncodeToString(body)) || !strings.Contains(string(result.Files[0].Body), "AVIF decoding failed") {
		t.Fatal(result, err)
	}
	if _, err := bilibili.AVIFPreview([]byte("not-an-image")); err == nil {
		t.Fatal("accepted invalid AVIF")
	}
}

func TestGRPCExportUsesTheAttachedDescriptorForCustomMethods(t *testing.T) {
	protocol, _ := businessProtocol(t)
	schemas, err := netplane.CompileProto(context.Background(), map[string]string{"custom.proto": `syntax="proto3";package fixture.custom;message Request{int64 ad_id=1;}message Reply{}service Ads{rpc Show(Request) returns(Reply);}`}, []string{"custom.proto"})
	if err != nil {
		t.Fatal(err)
	}
	custom, err := bilibili.NewProtocol(schemas.Files)
	if err != nil {
		t.Fatal(err)
	}
	message, err := custom.Encode("fixture.custom.Request", []byte(`{"ad_id":"9223372036854775807"}`))
	if err != nil {
		t.Fatal(err)
	}
	body, err := netplane.EncodeUnary(message, "identity")
	if err != nil {
		t.Fatal(err)
	}
	set := &descriptorpb.FileDescriptorSet{}
	schemas.Files.RangeFiles(func(file protoreflect.FileDescriptor) bool {
		set.File = append(set.File, protodesc.ToFileDescriptorProto(file))
		return true
	})
	descriptor, err := proto.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	result, err := protocol.ExportCommand("grpcurl", bilibili.ExportInput{Flow: contracts.Flow{Method: "POST", URL: "https://fixture.invalid/fixture.custom.Ads/Show"}, Body: body, Descriptor: descriptor})
	if err != nil || len(result.Files) != 2 || !bytes.Equal(result.Files[0].Body, descriptor) || !strings.Contains(string(result.Files[1].Body), `"ad_id":"9223372036854775807"`) || !strings.Contains(result.Command, "fixture.custom.Ads/Show") {
		t.Fatal(result, err)
	}
}

func TestExportedCurlActuallyReplaysLocalBinaryAndEmptyHeaders(t *testing.T) {
	if _, err := exec.LookPath("curl"); err != nil {
		t.Skip("curl not installed")
	}
	protocol, _ := businessProtocol(t)
	body := []byte{0, 255, 1, 2}
	received := make(chan bool, 1)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		actual, _ := io.ReadAll(r.Body)
		_, emptyPresent := r.Header["X-Empty"]
		if r.RequestURI != "/a/../feed?q=[1]" || !bytes.Equal(actual, body) || !emptyPresent || r.Header.Get("X-Value") != "quote'$(false)" {
			t.Errorf("export changed request: uri=%s headers=%v body=%x", r.RequestURI, r.Header, actual)
		}
		if r.Header.Get("Content-Type") != "" || r.Header.Get("User-Agent") != "" {
			t.Error("curl introduced absent source headers")
		}
		received <- true
		w.Write([]byte("fixture"))
	}))
	defer server.Close()
	exported, err := protocol.ExportCommand("curl", bilibili.ExportInput{Flow: contracts.Flow{Method: "POST", URL: server.URL + "/a/../feed?q=[1]", RequestHeaders: map[string]string{"x-empty": "", "x-value": "quote'$(false)"}}, Body: body})
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	for _, file := range exported.Files {
		if err := os.WriteFile(filepath.Join(directory, file.Path), file.Body, 0600); err != nil {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	command := exec.CommandContext(ctx, "sh", "-c", exported.Command)
	command.Dir = directory
	command.Env = append(os.Environ(), "NO_PROXY=127.0.0.1")
	if output, err := command.CombinedOutput(); err != nil {
		t.Fatal(err, string(output))
	}
	select {
	case <-received:
	default:
		t.Fatal("exported command did not reach local counterpart")
	}
}
