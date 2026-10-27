package proxyroute

import (
	"reflect"
	"strings"
	"testing"
)

func TestTCPPortsIncludesOutboundAndClosingSocketsInBothFamilies(t *testing.T) {
	raw := "  sl local_address rem_address st tx_queue rx_queue\n" +
		"0: 0100007F:C000 00000000:0000 0A 0:0\n" +
		"1: 36D1130A:C001 0100007F:01BB 01 0:0\n" +
		"2: 00000000:0000 00000000:0000 07 0:0\n" +
		"  sl local_address remote_address st tx_queue rx_queue\n" +
		// Actual ANA_AN00 IPv6 closing socket that prevented adb reverse.
		"500: 408408245CE630B424B6FD59BA60A19B:C004 4F870824040A00200000470008000000:0050 09 00000001:00000001\n" +
		"501: 0000000000000000FFFF00000100007F:C005 0000000000000000FFFF00000100007F:9147 06 0:0\n"
	got, err := TCPPorts([]byte(raw))
	want := map[int]bool{49152: true, 49153: true, 49156: true, 49157: true}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal(got, err)
	}
	for _, broken := range []string{
		strings.TrimSuffix(raw, "\n"),
		strings.Replace(raw, ":C004", ":GGGG", 1),
		strings.Replace(raw, "408408245CE630B424B6FD59BA60A19B", "bad-address", 1),
		strings.Split(raw, "  sl local_address remote_address")[0],
		"permission denied\n",
	} {
		if got, err := TCPPorts([]byte(broken)); err == nil || got != nil {
			t.Fatal("partial inventory accepted", got, err)
		}
	}
}
