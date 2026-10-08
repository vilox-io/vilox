//go:build vela_bilibili

package main

import (
	network "vela.local/network"
	"vela.local/network/providers/bilibili"
)

func protocolProfiles() []network.ProtocolProfile { return []network.ProtocolProfile{bilibili.New()} }
