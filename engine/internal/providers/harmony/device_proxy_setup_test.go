package harmony

import "testing"

func proxySetupNode(nodeType, id, text string, clickable bool, children ...hdcLayoutNode) hdcLayoutNode {
	attributes := map[string]string{
		"type":   nodeType,
		"id":     id,
		"text":   text,
		"bounds": "[0,0][100,100]",
	}
	if clickable {
		attributes["clickable"] = "true"
	}
	return hdcLayoutNode{Attributes: attributes, Children: children}
}

func proxySetupTree(children ...hdcLayoutNode) []wlanNode {
	return flattenHdcTree(hdcLayoutNode{
		Attributes: map[string]string{
			"type":   "root",
			"bounds": "[0,0][1256,2760]",
		},
		Children: children,
	})
}

func proxySetupDetailTree(network, status string, hasStatus, disconnect, proxyRow bool) []wlanNode {
	children := []hdcLayoutNode{
		proxySetupNode("Text", "wifi_config_menu.title_id", network, false),
	}
	if hasStatus {
		children = append(children, proxySetupNode("Text", "wifi_config_menu.ap_state.result", status, false))
	}
	if disconnect {
		children = append(children, proxySetupNode("Row", "wifi_config_menu."+disconnectRowIDSuffix, "Disconnect", true))
	}
	if proxyRow {
		children = append(children, proxySetupNode("Row", "wifi_config_menu."+proxyRowIDSuffix, "Proxy", true))
	}
	return proxySetupTree(children...)
}

func proxySetupWLANListTree(rowID, network, status string) []wlanNode {
	return proxySetupTree(
		proxySetupNode("List", "wifi_list.AvailableWlan", "", false),
		proxySetupNode("Row", rowID, "", true,
			proxySetupNode("Text", rowID+".title", network, false),
			proxySetupNode("Text", rowID+".desp", status, false),
		),
	)
}

func TestWLANNetworkConnectedDetail(t *testing.T) {
	cases := []struct {
		name      string
		nodes     []wlanNode
		network   string
		connected bool
	}{
		{
			name:      "connected ap_state in English",
			nodes:     proxySetupDetailTree("LabWifi", "Connected", true, true, true),
			network:   "LabWifi",
			connected: true,
		},
		{
			name:      "connected ap_state in Chinese",
			nodes:     proxySetupDetailTree("LabWifi", "已连接", true, true, true),
			network:   "LabWifi",
			connected: true,
		},
		{
			name:      "connected ap_state without disconnect anchor",
			nodes:     proxySetupDetailTree("LabWifi", "Connected", true, false, true),
			network:   "LabWifi",
			connected: true,
		},
		{
			name:      "detail without ap_state uses disconnect anchor",
			nodes:     proxySetupDetailTree("LabWifi", "", false, true, true),
			network:   "LabWifi",
			connected: true,
		},
		{
			name:      "detail without ap_state and only proxy row is unproven",
			nodes:     proxySetupDetailTree("LabWifi", "", false, false, true),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "wrong network is rejected",
			nodes:     proxySetupDetailTree("OtherWifi", "Connected", true, true, true),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "disconnected ap_state is rejected",
			nodes:     proxySetupDetailTree("LabWifi", "Disconnected", true, true, true),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "disconnected ap_state in Chinese is rejected",
			nodes:     proxySetupDetailTree("LabWifi", "未连接", true, true, true),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "offline ap_state is rejected",
			nodes:     proxySetupDetailTree("LabWifi", "Offline", true, true, true),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "connected without internet is rejected",
			nodes:     proxySetupDetailTree("LabWifi", "Connected, no internet", true, true, true),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "empty ap_state is rejected",
			nodes:     proxySetupDetailTree("LabWifi", "", true, true, true),
			network:   "LabWifi",
			connected: false,
		},
		{
			name: "detail without identity anchor is rejected",
			nodes: proxySetupTree(
				proxySetupNode("Text", "wifi_config_menu.title_id", "LabWifi", false),
				proxySetupNode("Text", "wifi_config_menu.ap_state.result", "Connected", false),
			),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "empty expected network is rejected",
			nodes:     proxySetupDetailTree("LabWifi", "Connected", true, true, true),
			network:   "",
			connected: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := wlanNetworkConnected(tc.nodes, tc.network); got != tc.connected {
				t.Fatalf("wlanNetworkConnected() = %v, want %v", got, tc.connected)
			}
		})
	}
}

func TestWLANNetworkConnectedWLANList(t *testing.T) {
	const rowID = "wifi_list.AvailableWlan.0"

	cases := []struct {
		name      string
		nodes     []wlanNode
		network   string
		connected bool
	}{
		{
			name:      "connected row matches network",
			nodes:     proxySetupWLANListTree(rowID, "LabWifi", "Connected"),
			network:   "LabWifi",
			connected: true,
		},
		{
			name:      "connected row in Chinese matches network",
			nodes:     proxySetupWLANListTree(rowID, "LabWifi", "已连接"),
			network:   "LabWifi",
			connected: true,
		},
		{
			name:      "connected row with sharing hint matches network",
			nodes:     proxySetupWLANListTree(rowID, "LabWifi", "已连接 (可碰一碰分享)"),
			network:   "LabWifi",
			connected: true,
		},
		{
			name:      "connected row for another network is rejected",
			nodes:     proxySetupWLANListTree(rowID, "OtherWifi", "Connected"),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "disconnected row is rejected",
			nodes:     proxySetupWLANListTree(rowID, "LabWifi", "Not connected"),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "offline row is rejected",
			nodes:     proxySetupWLANListTree(rowID, "LabWifi", "已连接，但无法访问互联网"),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "offline row in English is rejected",
			nodes:     proxySetupWLANListTree(rowID, "LabWifi", "Connected, no internet"),
			network:   "LabWifi",
			connected: false,
		},
		{
			name:      "empty expected network is rejected",
			nodes:     proxySetupWLANListTree(rowID, "LabWifi", "Connected"),
			network:   "",
			connected: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := wlanNetworkConnected(tc.nodes, tc.network); got != tc.connected {
				t.Fatalf("wlanNetworkConnected() = %v, want %v", got, tc.connected)
			}
		})
	}
}

func TestWLANNetworkConnectedRejectsProxyPage(t *testing.T) {
	nodes := proxySetupTree(
		proxySetupNode("Text", "wifi_config_menu.title_id", "LabWifi", false),
		proxySetupNode("Text", "wifi_config_menu.ap_state.result", "Connected", false),
		proxySetupNode("Row", "wifi_config_menu."+disconnectRowIDSuffix, "Disconnect", true),
		proxySetupNode("Column", "key_proxy_option_manual", "Manual", true),
		proxySetupNode("Column", "key_proxy_option_none", "None", true),
	)
	if wlanNetworkConnected(nodes, "LabWifi") {
		t.Fatal("proxy editor must not count as a confirmed connected network")
	}
}
