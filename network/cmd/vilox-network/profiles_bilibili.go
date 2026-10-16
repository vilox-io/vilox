//go:build vilox_bilibili

package main

import (
	network "vilox.local/network"
	"vilox.local/network/providers/bilibili"
)

func protocolProfiles() []network.ProtocolProfile { return []network.ProtocolProfile{bilibili.New()} }
