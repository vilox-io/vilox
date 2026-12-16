package netplane

// The capture plane's protocol codec surface lives in the public
// dev.vilox/sdk/network package so plugins build on the same implementation
// without importing Engine internals. These aliases keep the capture
// implementation's existing references intact; they are not a second contract.

import (
	"context"

	"github.com/vilox-io/vilox/engine/contracts"
	public "github.com/vilox-io/vilox/sdk/network"
)

type GRPCMessage = public.GRPCMessage

var DecodeGRPC = public.DecodeGRPC
var EncodeGRPC = public.EncodeGRPC
var DecodeUnary = public.DecodeUnary
var DecodeHTTPContent = public.DecodeHTTPContent

type Schemas = public.Schemas

func ValidRequestHeaderOverrideName(name string) bool {
	return public.ValidRequestHeaderOverrideName(name)
}

func LoadProto(ctx context.Context, sources map[string]string, roots []string, descriptorBase64 string) (*Schemas, error) {
	return public.LoadProto(ctx, sources, roots, descriptorBase64)
}

type Patch = contracts.ProtoPatch

func ValidateNetworkEnvironment(value contracts.NetworkEnvironment) error {
	if err := contracts.Validate("NetworkEnvironment", value); err != nil {
		return err
	}
	return public.ValidateNetworkEnvironment(value)
}
