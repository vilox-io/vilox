package iossimcapture

import "context"

// macOS NetworkExtension gives the provider one app-message IPC client at a
// time. A second establish request makes the extension log "IPC is already
// established" and detaches both clients, so each child's sendProviderMessage
// fails. Every vilox-desktop child that can reach sendProviderMessage
// (registry-operation and registry-read) holds this host-wide token for its
// whole lifetime. The token is a leaf: no holder acquires another lock or
// token while owning it, and a writer's token is released by the goroutine that
// reaps its child, never by a caller.
var providerIPC = make(chan struct{}, 1)

func acquireProviderIPC(ctx context.Context) error {
	select {
	case providerIPC <- struct{}{}:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func releaseProviderIPC() { <-providerIPC }

func releaseWriterIPC(request RegistryRequest) {
	if !request.Bootstrap {
		releaseProviderIPC()
	}
}
