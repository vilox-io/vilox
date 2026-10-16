//go:build !vilox_bilibili

package main

import network "vilox.local/network"

func protocolProfiles() []network.ProtocolProfile { return nil }
