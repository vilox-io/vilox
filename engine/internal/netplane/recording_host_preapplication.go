package netplane

import (
	"context"
	"errors"
	"reflect"

	"dev.vilox/engine/internal/contracts"
)

// The TLS owner can reject the initial handshake before handing the connection
// to any application reader. Reuse its immutable protocol-alert proof, as
// request coverage already does. An EOF, timeout, cancellation, empty Flow list
// or failed handshake by itself cannot establish this domain.
func (n *Netplane) recordingTLSPreapplication(ctx context.Context, workspace string, binding contracts.Binding, host *tcpHostReceipt, native *hostCaptureTCPTerminal, through int64) (*requestSourceGap, error) {
	if !native.hostDeliveredPrefixMatches(host) || host.Protocol != "tls" ||
		host.Terminal != "transparent_tls_handshake_failed" || host.TLSHandshakeComplete || !host.TLSRecordBoundaries ||
		host.Cancelled || host.CloseError != "" || host.Wire.ReadError != "" || host.DecodedRequests != 0 || len(host.HTTPRetirement) != 0 {
		return nil, nil
	}
	var result *requestSourceGap
	var cursor int64
	for {
		page, err := n.DB.NetworkCaptureGapPage(ctx, workspace, binding.BindingID, 0, through, cursor)
		if err != nil {
			return nil, err
		}
		for _, event := range page {
			cursor = event.Sequence
			var source requestSourceGap
			if err := contracts.DecodeJSON(event.Body, &source); err != nil {
				return nil, err
			}
			if source.NativeConnectionID != host.NativeConnectionID || source.TLSPreapplicationEvidenceRef == "" {
				continue
			}
			if source.SessionID != binding.SessionID || source.BindingID != binding.BindingID || source.DeviceID != binding.DeviceID ||
				source.Generation != binding.Revision || source.Protocol != "tls" || source.Reason != "transparent_http_capture_incomplete" ||
				source.CaptureSourceID != host.TunnelID || source.TunnelID != host.TunnelID || !source.TLSPreapplication.matches(source) {
				return nil, errors.New("NETWORK_RECORDING_TLS_PREAPPLICATION_OWNER_CHANGED")
			}
			valid, err := n.verifyTLSPreapplicationGap(ctx, workspace, source)
			if err != nil {
				return nil, err
			}
			if !valid {
				return nil, errors.New("NETWORK_RECORDING_TLS_PREAPPLICATION_UNCONFIRMED")
			}
			if result != nil && !reflect.DeepEqual(*result, source) {
				return nil, errors.New("NETWORK_RECORDING_TLS_PREAPPLICATION_CHANGED")
			}
			copy := source
			result = &copy
		}
		if len(page) < 100 {
			return result, nil
		}
	}
}
