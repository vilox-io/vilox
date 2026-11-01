package bilibili_test

import (
	"context"
	"testing"

	"dev.vilox/engine/internal/netplane/bilibili"
)

func TestDescriptorContextBindsCompleteBytesAndSource(t *testing.T) {
	bundle, err := bilibili.CompileBapis(context.Background(), bilibili.BapisInput{Repository: "../../../..", Reference: "HEAD", Directory: "engine/internal/netplane/bilibili/schemas", Roots: []string{"bilibili/broadcast/v1/broadcast.proto"}})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := bilibili.DescriptorContext(bundle); err != nil {
		t.Fatal(err)
	}
	tampered := bundle
	tampered.Descriptor = append([]byte{}, bundle.Descriptor...)
	tampered.Descriptor[0] ^= 1
	if _, err := bilibili.DescriptorContext(tampered); err == nil {
		t.Fatal("changed descriptor accepted")
	}
	incomplete := bundle
	incomplete.Complete = false
	if _, err := bilibili.DescriptorContext(incomplete); err == nil {
		t.Fatal("incomplete source accepted")
	}
	failed := bundle
	failed.Source.FailedModules = map[string]string{"module": "failed"}
	if _, err := bilibili.DescriptorContext(failed); err == nil {
		t.Fatal("failed module accepted")
	}
}
