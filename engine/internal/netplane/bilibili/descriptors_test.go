package bilibili

import (
	"context"
	"path/filepath"
	"testing"

	"dev.vilox/engine/internal/digest"
	"dev.vilox/engine/internal/netplane"
)

func TestBapisCompilesARealGitReferenceAndItsImportClosureWithoutCheckout(t *testing.T) {
	repository, err := filepath.Abs("../../../..")
	if err != nil {
		t.Fatal(err)
	}
	input := BapisInput{Repository: repository, Directory: "engine/internal/netplane/bilibili/schemas", Reference: "HEAD", Roots: []string{"bilibili/broadcast/v1/broadcast.proto"}}
	bundle, err := CompileBapis(context.Background(), input)
	if err != nil {
		t.Fatal(err)
	}
	if !bundle.Complete || bundle.Source.Kind != "bapis" || bundle.Source.Reference != "HEAD" || len(bundle.Source.Commit) != 40 || bundle.Source.SHA256 != digest.Hash(bundle.Descriptor) {
		t.Fatal(bundle.Source)
	}
	schemas, err := netplane.DescriptorSet(bundle.Descriptor)
	if err != nil {
		t.Fatal(err)
	}
	protocol, _ := NewProtocol(schemas.Files)
	if name, err := protocol.MethodMessage("/sub?platform=web", "request"); err != nil || name != "bilibili.broadcast.v1.BroadcastFrame" {
		t.Fatal("compiled descriptor is not usable through the real resolver", name, err)
	}
	imported, err := ImportDescriptor(bundle.Descriptor, "captured.desc")
	if err != nil || imported.Source.Kind != "desc" || imported.Source.SHA256 != bundle.Source.SHA256 {
		t.Fatal(imported.Source, err)
	}
	input.Reference = "refs/heads/does-not-exist-vilox-fixture"
	if _, err := CompileBapis(context.Background(), input); err == nil || err.Error() != "BILIBILI_BAPIS_REFERENCE_UNAVAILABLE" {
		t.Fatal("reference silently fell back to checkout", err)
	}
	input.Reference, input.Roots = "HEAD", []string{"../../credentials.proto"}
	if _, err := CompileBapis(context.Background(), input); err == nil || err.Error() != "BILIBILI_BAPIS_IMPORT_INVALID" {
		t.Fatal("import escaped the explicit source directory", err)
	}
}
