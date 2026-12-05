package api

import "testing"

func TestMergeCaptureHosts(t *testing.T) {
	existing := []string{"*.example.com"}
	plugin := []string{"*.biliapi.net", "*.bilibili.co", "*.biliapi.net", "*.example.com"}
	got := mergeCaptureHosts(existing, plugin)
	want := map[string]bool{"*.example.com": true, "*.biliapi.net": true, "*.bilibili.co": true}
	if len(got) != len(want) {
		t.Fatalf("len=%d want %d: %v", len(got), len(want), got)
	}
	for _, h := range got {
		if !want[h] {
			t.Fatalf("unexpected host %q in %v", h, got)
		}
	}
	// existing entries stay first, plugin entries appended in order
	if got[0] != "*.example.com" {
		t.Fatalf("existing order not preserved: %v", got)
	}
}

func TestMergeCaptureHostsEmptyExisting(t *testing.T) {
	got := mergeCaptureHosts(nil, []string{"*.bilibili.co"})
	if len(got) != 1 || got[0] != "*.bilibili.co" {
		t.Fatalf("got %v", got)
	}
}
