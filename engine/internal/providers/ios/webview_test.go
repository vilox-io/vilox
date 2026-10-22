package ios

import "testing"

func TestPhysicalWebInspectorProcessMustBelongToExactInstalledBundle(t *testing.T) {
	apps := []physicalApp{{ID: "dev.vilox.demo", URL: "file:///private/containers/A/Demo.app"}}
	processes := []physicalProcess{{PID: 10, Executable: "file:///private/containers/A/Demo.app/Demo"}, {PID: 11, Executable: "file:///private/containers/A/Demo.app.evil/Evil"}}
	owner, err := physicalWebViewOwner("dev.vilox.demo", apps, processes)
	if err != nil || owner.ProcessID != "10" || owner.ProcessStart != "" {
		t.Fatal(owner, err)
	}
	if _, err := physicalWebViewOwner("other.app", apps, processes); err == nil {
		t.Fatal("another bundle accepted")
	}
	if _, err := physicalWebViewOwner("dev.vilox.demo", apps, append(processes, physicalProcess{PID: 12, Executable: "file:///private/containers/A/Demo.app/Another"})); err == nil {
		t.Fatal("ambiguous main process accepted")
	}
}
func TestRSDInspectorServiceRequiresSelectedHardwareIdentity(t *testing.T) {
	handshake := map[string]any{"MessageType": "Handshake", "Properties": map[string]any{"UniqueDeviceID": "selected-phone"}, "Services": map[string]any{"com.apple.webinspector.shim.remote": map[string]any{"Port": "12345"}}}
	if port, err := inspectorServicePort(handshake, "selected-phone"); err != nil || port != 12345 {
		t.Fatal(port, err)
	}
	if _, err := inspectorServicePort(handshake, "another-phone"); err == nil {
		t.Fatal("RSD address substituted for hardware identity")
	}
	handshake["Services"] = map[string]any{}
	if _, err := inspectorServicePort(handshake, "selected-phone"); err == nil {
		t.Fatal("missing shim silently fell back to another service")
	}
}
