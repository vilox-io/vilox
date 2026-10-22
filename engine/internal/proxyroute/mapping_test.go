package proxyroute

import "testing"

func TestReverseInventorySeparatesDirectionTargetAndExactPorts(t *testing.T) {
	mappings, err := HDCInventory([]byte("neighbor tcp:4500 tcp:8001 [Reverse]\nphone tcp:45000 tcp:8002 [Reverse]\nphone tcp:4500 tcp:8001 [Forward]\n"))
	if err != nil {
		t.Fatal(err)
	}
	if present, err := ReverseMatch(mappings, "phone", "tcp:4500", "tcp:8001"); err != nil || present {
		t.Fatal("neighbor/forward/prefix match became this phone's reverse", present, err)
	}
	if HDCUnambiguous(mappings, "phone", "tcp:4500", "tcp:8001") == nil {
		t.Fatal("directionless HDC deletion could target a forward")
	}
	for _, raw := range []string{"", "phone tcp:bad tcp:8001 [Reverse]", "phone tcp:4500 tcp:8001", "[Fail] unavailable"} {
		if _, err := HDCInventory([]byte(raw)); err == nil {
			t.Fatal("malformed inventory became absence proof", raw)
		}
	}
	if empty, err := HDCInventory([]byte("[Empty]\n")); err != nil || len(empty) != 0 {
		t.Fatal(empty, err)
	}
}

func TestADBReverseTransportTagIsNotInventedHardwareIdentity(t *testing.T) {
	mappings, err := ADBReverseInventory([]byte("UsbFfs tcp:4500 tcp:8001\nUsbFfs localabstract:other localabstract:peer\n"))
	if err != nil {
		t.Fatal(err)
	}
	if present, err := ReverseMatch(mappings, "", "tcp:4500", "tcp:8001"); err != nil || !present {
		t.Fatal(present, err)
	}
	if _, err := ReverseMatch(mappings, "", "tcp:4500", "tcp:9999"); err == nil {
		t.Fatal("changed host endpoint was considered owned")
	}
}
