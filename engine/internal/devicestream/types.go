// Package devicestream owns transport resources, not App SDK protocols or
// permission decisions. Authority admits a bridge before handing it this port.
package devicestream

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"net"
	"strconv"

	"dev.vilox/engine/internal/contracts"
)

type Request struct {
	StreamID      string `json:"streamId"`
	DeviceID      string `json:"deviceId"`
	PluginID      string `json:"pluginId"`
	PluginVersion string `json:"pluginVersion"`
	BridgeID      string `json:"bridgeId"`
	AppID         string `json:"appId"`
	HoldID        string `json:"holdId"`
	AttemptID     string `json:"attemptId,omitempty"`
}

// Resolver reads the installed, enabled, version-pinned extension contribution.
// Ports and addresses are deliberately absent from the caller's Request.
type Resolver func(context.Context, string, string, string, string) (Declaration, error)
type Declaration struct {
	DevicePort     int    `json:"devicePort"`
	ManifestSHA256 string `json:"manifestSha256"`
}

type Plan struct {
	Kind     string            `json:"kind"` // socket, forward or shared-host
	Metadata map[string]string `json:"metadata"`
}

type Record struct {
	Request
	WorkspaceID          string            `json:"workspaceId"`
	Platform             string            `json:"platform"`
	RuntimeKind          string            `json:"runtimeKind"`
	PlatformIdentityRef  string            `json:"platformIdentityRef"`
	DebugTarget          string            `json:"debugTarget"`
	BootIdentity         string            `json:"bootIdentity,omitempty"`
	ConnectionGeneration string            `json:"connectionGeneration"`
	Epoch                string            `json:"epoch"`
	NativeSessionID      string            `json:"nativeSessionId"`
	OwnerKind            string            `json:"ownerKind"`
	OwnerID              string            `json:"ownerId"`
	DevicePort           int               `json:"devicePort"`
	ManifestSHA256       string            `json:"manifestSha256"`
	HostAddress          string            `json:"hostAddress"`
	Kind                 string            `json:"kind"`
	State                string            `json:"state"`
	Operation            string            `json:"operation"`
	ResourceID           string            `json:"resourceId"`
	StudioInstance       string            `json:"studioInstance"`
	Metadata             map[string]string `json:"metadata"`
	PayloadHash          string            `json:"payloadHash"`
	ProofRef             string            `json:"proofRef,omitempty"`
	ErrorCode            string            `json:"errorCode,omitempty"`
	Pairing              *PairingProof     `json:"pairing,omitempty"`
	HostOwner            *HostOwner        `json:"hostOwner,omitempty"`
	CreatedAt            string            `json:"createdAt"`
	UpdatedAt            string            `json:"updatedAt"`
}

// PairingProof is supplied only by Authority after an explicit native-device
// mapping and the extension's actual SDK handshake. SDKIdentity is opaque here;
// it is never substituted for PlatformIdentityRef or a platform UDID.
type PairingProof struct {
	PlatformIdentityRef  string `json:"platformIdentityRef"`
	ConnectionGeneration string `json:"connectionGeneration"`
	AppID                string `json:"appId"`
	HoldID               string `json:"holdId"`
	Epoch                string `json:"epoch"`
	NativeSessionID      string `json:"nativeSessionId"`
	SDKIdentity          string `json:"sdkIdentity"`
	ProofRef             string `json:"proofRef"`
}

// Socket descriptors stay in the Engine process; they are never inherited by
// the extension bridge. Recovery may retire them only from this exact identity.
type HostOwner struct {
	HostBoot     string `json:"hostBoot"`
	PID          int    `json:"pid"`
	UID          int    `json:"uid"`
	StartSeconds uint64 `json:"startSeconds"`
	StartMicros  uint64 `json:"startMicros"`
	Executable   string `json:"executable"`
}

type OwnerObserver interface {
	Current(context.Context) (HostOwner, error)
	ConfirmRetired(context.Context, HostOwner) (string, error)
}

// Plan is read-only. Open dispatches once. A nil connection is permitted only
// for a real, inventory-verified forward whose listener belongs to the carrier.
// Socket carriers hand their established connection to this manager's listener.
type Carrier interface {
	Plan(context.Context, contracts.Device, int, string) (Plan, error)
	Open(context.Context, Record) (net.Conn, string, error)
	Verify(context.Context, Record) error
	Close(context.Context, Record) (string, error)
	ConfirmAbsent(context.Context, Record) (string, error)
}

type Error struct {
	Code         string
	BeforeEffect bool
	ClosedProof  string
	Cause        error
}

func (e *Error) Error() string { return e.Code }
func (e *Error) Unwrap() error { return e.Cause }
func Reject(code string) error { return &Error{Code: code, BeforeEffect: true} }
func BeforeEffect(err error) bool {
	var failure *Error
	return errors.As(err, &failure) && failure.BeforeEffect
}

func Device(r Record) contracts.Device {
	return contracts.Device{DeviceID: r.DeviceID, Platform: r.Platform, Kind: r.RuntimeKind,
		PlatformIdentityRef: r.PlatformIdentityRef, DebugTarget: r.DebugTarget,
		BootIdentity: r.BootIdentity, ConnectionGeneration: r.ConnectionGeneration, HoldID: r.HoldID, Epoch: r.Epoch, SessionID: r.NativeSessionID}
}

func Proof(kind string, r Record) string {
	h := sha256.Sum256([]byte(r.StreamID + "\x00" + r.PlatformIdentityRef + "\x00" + r.DebugTarget + "\x00" +
		r.ConnectionGeneration + "\x00" + r.BootIdentity + "\x00" + r.HostAddress + "\x00" + strconv.Itoa(r.DevicePort) + "\x00" +
		r.HoldID + "\x00" + r.Epoch + "\x00" + r.NativeSessionID + "\x00" + r.ManifestSHA256))
	return kind + ":" + hex.EncodeToString(h[:])
}
