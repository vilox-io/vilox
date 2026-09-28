package network

import "testing"

func TestDescribeProtocolPresenceAndRpc(t *testing.T) {
	r := testRegistry(t)
	method, err := r.Describe("/example.Search/Find", 0, 40)
	if err != nil || method["kind"] != "rpc" || method["response"] == nil {
		t.Fatalf("RPC metadata unavailable: %v %v", method, err)
	}
	message, err := r.Describe("example.Response", 0, 40)
	if err != nil {
		t.Fatal(err)
	}
	fields := message["fields"].([]map[string]any)
	if fields[1]["implicitDefault"] != "0" || fields[3]["hasPresence"] != true {
		t.Fatalf("wrong presence or int64: %v", fields)
	}
	if _, invented := fields[3]["implicitDefault"]; invented {
		t.Fatal("optional presence was replaced with an implicit default")
	}
	page, _ := r.Describe("", 0, 1)
	if len(page["symbols"].([]string)) != 1 || page["nextOffset"] != 1 {
		t.Fatal("missing continuation")
	}
	if _, err = r.Describe("not.a.real.Message", 0, 40); err == nil {
		t.Fatal("invented unknown protocol")
	}
}
