//go:build !darwin || !cgo

package netplane

import (
	"context"
	"dev.vilox/engine/internal/proxyroute/iossimcapture"
	"errors"
)

func observeHostProviderAbsent(context.Context, iossimcapture.Component, string) (hostProviderAbsence, error) {
	return hostProviderAbsence{}, errors.New("HOST_CAPTURE_PROVIDER_RETIREMENT_REQUIRES_DARWIN_LIBPROC")
}
