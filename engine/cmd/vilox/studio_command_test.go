package main

import (
	"context"
	"net/url"
	"strings"
	"testing"
)

func TestStudioTargetsRoundTripExactWorkspaceDeviceAndRun(t *testing.T) {
	for _, page := range []string{"inspect", "record", "debug"} {
		target, err := studioTarget("http://127.0.0.1:12345/", page, "workspace & # 中文", "device/?&", "run=#")
		if err != nil {
			t.Fatal(err)
		}
		fragment := strings.SplitN(target, "#", 2)[1]
		parts := strings.SplitN(fragment, "?", 2)
		query, err := url.ParseQuery(parts[1])
		if err != nil || parts[0] != "/"+page || query.Get("workspaceId") != "workspace & # 中文" || query.Get("deviceId") != "device/?&" || query.Get("runId") != "run=#" {
			t.Fatal(target, query, err)
		}
	}
	for _, base := range []string{"https://127.0.0.1:1234/", "http://remote.test:1234/", "http://127.0.0.1:1234/?token=secret", "http://127.0.0.1:1234/#route", "http://user@127.0.0.1:1234/"} {
		if _, err := studioTarget(base, "inspect", "w", "d", ""); err == nil {
			t.Fatal(base)
		}
	}
}
func TestStudioSelectionUsesActualWorkspaceAndDeviceWithoutManualInput(t *testing.T) {
	h := newBlackBoxHost(t, 0)
	workspace := h.workspace(t, "selected Studio target")
	ctx := context.Background()
	if err := validateStudioSelection(ctx, h.cli, workspace, "fake-device-1"); err != nil {
		t.Fatal(err)
	}
	if err := validateStudioSelection(ctx, h.cli, "foreign", "fake-device-1"); err == nil {
		t.Fatal("foreign workspace accepted")
	}
	if err := validateStudioSelection(ctx, h.cli, workspace, "missing-device"); err == nil {
		t.Fatal("missing device accepted")
	}
}
