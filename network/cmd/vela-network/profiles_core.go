//go:build !vela_bilibili

package main

import network "vela.local/network"

func protocolProfiles() []network.ProtocolProfile { return nil }
