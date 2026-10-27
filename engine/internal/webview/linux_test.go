package webview

import (
	"reflect"
	"strings"
	"testing"
)

const unixInventoryHeader = "Num       RefCount Protocol Flags    Type St Inode Path\n"

func TestAndroidSocketsSelectsStreamListenerWithoutCountingItsConnections(t *testing.T) {
	processes := []LinuxProcess{{PID: "3971", UID: "10139", Name: "dev.vilox.demo"}}
	// Listener and connected rows were captured together from emulator-5580 at
	// 2026-10-20T21:16:21.578859Z. Queued/disconnected rows additionally exercise
	// unix_seq_show's other non-listening states without claiming device proof.
	listener := "0000000000000000: 00000002 00000000 00010000 0001 01 678063 @webview_devtools_remote_3971\n"
	connections := "0000000000000000: 00000003 00000000 00000000 0001 03 681494 @webview_devtools_remote_3971\n" +
		"0000000000000000: 00000002 00000000 00000000 0001 02 0 @webview_devtools_remote_3971\n" +
		"0000000000000000: 00000002 00000000 00000000 0001 04 0 @webview_devtools_remote_3971\n"
	want := []UnixSocket{{Name: "webview_devtools_remote_3971", PID: "3971", Inode: "678063"}}
	for _, rows := range []string{listener, connections + listener, listener + connections} {
		got, err := AndroidSockets([]byte(unixInventoryHeader+rows), processes)
		if err != nil || !reflect.DeepEqual(got, want) {
			t.Fatal("listener changed when accepted connections appeared", got, err)
		}
	}
	if got, err := AndroidSockets([]byte(unixInventoryHeader+connections), processes); err != nil || len(got) != 0 {
		t.Fatal("connection without a listener was advertised as a debug server", got, err)
	}
}

func TestAndroidSocketsRejectsDuplicateRealListeners(t *testing.T) {
	processes := []LinuxProcess{{PID: "10"}, {PID: "11"}}
	first := "0000000000000000: 00000002 00000000 00010000 0001 01 900 @webview_devtools_remote_10\n"
	for name, second := range map[string]string{
		"same row":   first,
		"same name":  strings.Replace(first, "900", "901", 1),
		"same inode": strings.Replace(first, "remote_10", "remote_11", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := AndroidSockets([]byte(unixInventoryHeader+first+second), processes); err == nil || err.Error() != "WEBVIEW_UNIX_SOCKET_AMBIGUOUS" {
				t.Fatal("ambiguous listeners arbitrarily selected", err)
			}
		})
	}
}

func TestAndroidSocketsDoesNotAdvertiseNonStreamOrNonListeningEndpoints(t *testing.T) {
	processes := []LinuxProcess{{PID: "10"}}
	for name, columns := range map[string]string{
		"bound only":             "00000000 0001 01",
		"accepted":               "00000000 0001 03",
		"queued":                 "00000000 0001 02",
		"disconnected":           "00000000 0001 04",
		"datagram":               "00000000 0002 01",
		"seqpacket listener":     "00010000 0005 01",
		"listener connecting":    "00010000 0001 02",
		"listener connected":     "00010000 0001 03",
		"listener disconnecting": "00010000 0001 04",
	} {
		t.Run(name, func(t *testing.T) {
			row := "0000000000000000: 00000002 00000000 " + columns + " 900 @webview_devtools_remote_10\n"
			if got, err := AndroidSockets([]byte(unixInventoryHeader+row), processes); err != nil || len(got) != 0 {
				t.Fatal("non-listening stream endpoint advertised", got, err)
			}
		})
	}
}

func TestAndroidSocketsRequiresCompleteWellFormedInventory(t *testing.T) {
	processes := []LinuxProcess{{PID: "10"}}
	row := "0000000000000000: 00000002 00000000 00010000 0001 01 900 @webview_devtools_remote_10\n"
	for name, raw := range map[string]string{
		"empty":                "",
		"header without EOF":   strings.TrimSuffix(unixInventoryHeader, "\n"),
		"inexact header":       "Num RefCount Protocol Flags Type St Inode Path extra\n" + row,
		"partial last row":     unixInventoryHeader + strings.TrimSuffix(row, "\n"),
		"partial unused row":   unixInventoryHeader + row + "0000000000000000: 00000002\n",
		"blank row":            unixInventoryHeader + row + "\n",
		"invalid pointer":      unixInventoryHeader + strings.Replace(row, "0000000000000000:", "not-an-address:", 1),
		"missing colon":        unixInventoryHeader + strings.Replace(row, "0000000000000000:", "0000000000000000", 1),
		"invalid refs":         unixInventoryHeader + strings.Replace(row, "00000002", "0000000Z", 1),
		"short refs":           unixInventoryHeader + strings.Replace(row, "00000002", "2", 1),
		"wrong protocol":       unixInventoryHeader + strings.Replace(row, "00000000 ", "00000001 ", 1),
		"unknown flag":         unixInventoryHeader + strings.Replace(row, "00010000", "00020000", 1),
		"mixed flags":          unixInventoryHeader + strings.Replace(row, "00010000", "00010001", 1),
		"invalid flags":        unixInventoryHeader + strings.Replace(row, "00010000", "0001000Z", 1),
		"invalid type":         unixInventoryHeader + strings.Replace(row, "0001 01", "000Z 01", 1),
		"invalid state":        unixInventoryHeader + strings.Replace(row, "0001 01", "0001 ZZ", 1),
		"free state":           unixInventoryHeader + strings.Replace(row, "0001 01", "0001 00", 1),
		"unknown state":        unixInventoryHeader + strings.Replace(row, "0001 01", "0001 05", 1),
		"invalid inode":        unixInventoryHeader + strings.Replace(row, "900", "nine", 1),
		"overflow inode":       unixInventoryHeader + strings.Replace(row, "900", "18446744073709551616", 1),
		"noncanonical inode":   unixInventoryHeader + strings.Replace(row, "900", "0900", 1),
		"invalid unused entry": unixInventoryHeader + row + "0000000000000000: 00000002 00000000 BADFLAGS 0001 03 901 @unrelated\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := AndroidSockets([]byte(raw), processes); err == nil || err.Error() != "WEBVIEW_UNIX_INVENTORY_INVALID" {
				t.Fatal("malformed/truncated inventory was treated as complete", err)
			}
		})
	}
	if _, err := AndroidSockets([]byte(unixInventoryHeader+strings.Replace(row, "900", "0", 1)), processes); err == nil {
		t.Fatal("listener without assigned inode accepted")
	}
}

func TestAndroidSocketsPreservesPathAndProcessOwnershipBoundaries(t *testing.T) {
	processes := []LinuxProcess{{PID: "10"}}
	row := "0000000000000000: 00000002 00000000 00010000 0001 01 900 @webview_devtools_remote_10\n"
	other := "0000000000000000: 00000002 00000000 00010000 0001 01 901 @webview_devtools_remote_11\n" +
		"0000000000000000: 00000002 00000000 00010000 0001 01 902 @webview_devtools_remote_10 extra\n" +
		"0000000000000000: 00000002 00000000 00000000 0001 03 903\n"
	got, err := AndroidSockets([]byte(unixInventoryHeader+other+row), processes)
	if err != nil || !reflect.DeepEqual(got, []UnixSocket{{Name: "webview_devtools_remote_10", PID: "10", Inode: "900"}}) {
		t.Fatal("unowned process or longer socket path changed the selected endpoint", got, err)
	}
}

func TestAppProcessAndSocketRequireExactOwnership(t *testing.T) {
	table := []byte("PID UID NAME\n10 1001 dev.vilox.demo\n11 1001 dev.vilox.demo:renderer\n12 1002 dev.vilox.demo.evil\n13 1002 other.app\n")
	processes, err := ProcessTable(table, "dev.vilox.demo")
	if err != nil || len(processes) != 2 {
		t.Fatal(processes, err)
	}
	unix := []byte("Num RefCount Protocol Flags Type St Inode Path\n000: 00000002 00000000 00010000 0001 01 900 @webview_devtools_remote_10\n001: 00000002 00000000 00010000 0001 01 901 @webview_devtools_remote_12\n")
	sockets, err := AndroidSockets(unix, processes)
	if err != nil || len(sockets) != 1 || sockets[0].Inode != "900" {
		t.Fatal(sockets, err)
	}
	if OwnsSocket([]byte("lrwx------ 1 user user 64 x 5 -> socket:[901]\n"), "900") {
		t.Fatal("socket name/PID hint substituted for inode ownership")
	}
	if !OwnsSocket([]byte("lrwx------ 1 user user 64 x 5 -> socket:[900]\n"), "900") {
		t.Fatal("exact inode ownership missing")
	}
	if _, err := ProcessTable([]byte("PID UID NAME\n10 1001 dev.vilox.demo\n11 1001 dev.vilox.demo\n"), "dev.vilox.demo"); err == nil {
		t.Fatal("two main App processes were arbitrarily selected")
	}
}

func TestProcessTableReadsNamesWithSpacesWithoutChangingAppOwnership(t *testing.T) {
	// These kernel thread names appeared in ANA_AN00's actual ps output.
	table := []byte("  PID   UID NAME                       \n" +
		"  258     0 [virtual_voice p]\n" +
		"  315     0 [voice proxy wri]\n" +
		"  328     0 [RDR ISP]\n" +
		"30382     0 [vdec tvp task]\n" +
		"  100  1001 dev.vilox.demo\n" +
		"  101  1001 dev.vilox.demo:renderer\n" +
		"  102  1002 dev.vilox.demo:other-uid\n" +
		"  103  1001 dev.vilox.demo unrelated\n")
	got, err := ProcessTable(table, "dev.vilox.demo")
	want := []LinuxProcess{{"100", "1001", "dev.vilox.demo"}, {"101", "1001", "dev.vilox.demo:renderer"}}
	if err != nil || !reflect.DeepEqual(got, want) {
		t.Fatal("valid system names broke the exact App selection", got, err)
	}
	got, err = ProcessTable([]byte("PID UID NAME\n1 1001 dev.vilox.demo\n2 1001 dev.vilox.demo:two  spaces\n"), "dev.vilox.demo")
	if err != nil || len(got) != 2 || got[1].Name != "dev.vilox.demo:two  spaces" {
		t.Fatal("final column text changed", got, err)
	}
	for _, row := range []string{"bad 0 [RDR ISP]", "1 0", "1 0 duplicate"} {
		if _, err := ProcessTable([]byte("PID UID NAME\n1 1001 dev.vilox.demo\n"+row+"\n"), "dev.vilox.demo"); err == nil {
			t.Fatal("malformed or duplicate row accepted", row)
		}
	}
}

func TestLinuxProcessStartHandlesSpacesAndParentheses(t *testing.T) {
	stat := []byte("10 (name with (parentheses)) S 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16 17 18 9999 20\n")
	if start, err := ProcessStart(stat, "10"); err != nil || start != "9999" {
		t.Fatal(start, err)
	}
	if _, err := ProcessStart(stat, "11"); err == nil {
		t.Fatal("wrong PID accepted")
	}
}
func TestTCPDebugPortDoesNotAcceptAnotherUIDOrDuplicateListener(t *testing.T) {
	header := "sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"
	row := "0: 0100007F:2406 00000000:0000 0A 00000000:00000000 00:00000000 00000000 1001 0 900\n"
	if inode, err := TCPListener([]byte(header+row), 9222, "1001"); err != nil || inode != "900" {
		t.Fatal(inode, err)
	}
	if _, err := TCPListener([]byte(header+row), 9222, "1002"); err == nil {
		t.Fatal("another UID owns the inspector")
	}
	if _, err := TCPListener([]byte(header+row+row), 9222, "1001"); err == nil {
		t.Fatal("ambiguous debug socket accepted")
	}
}
