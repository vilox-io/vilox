package api

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strconv"

	"dev.vilox/engine/internal/authz"
	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/netplane"
	"dev.vilox/engine/internal/store"
)

func (s *Server) EnsureRunNetwork(ctx context.Context, workspace, deviceID, definitionHash string) (string, error) {
	device, err := s.Authority.Device(ctx, deviceID)
	if err != nil {
		return "", err
	}
	ca, err := netplane.ReadHostCA(s.Store)
	if err != nil {
		return "", err
	}
	if err := s.Authority.InstallDeviceCA(ctx, device, ca.PEM); err != nil {
		return "", err
	}
	session, err := s.startNetworkTestSession(ctx, authz.Operator(), workspace, store.ID("request"), networkTestSessionStartParams{
		DeviceID:       deviceID,
		DefinitionHash: definitionHash,
		CaptureScope:   contracts.NetworkCaptureScope{Kind: "explicit-proxy"},
		Authority:      contracts.NetworkCaptureAuthority{Kind: "definition", DefinitionHash: definitionHash},
	})
	if err != nil {
		return "", err
	}
	closeSession := func(cause error) error {
		return errors.Join(cause, s.Net.CloseSession(ctx, workspace, session.SessionRef))
	}
	if session.State != "ready" {
		return "", closeSession(fmt.Errorf("NETWORK_TEST_SESSION_NOT_READY: %s %s", session.State, session.Network.Code))
	}
	var stored netplane.Session
	if _, err := s.Store.GetInWorkspace(ctx, "network_session", session.SessionRef, workspace, &stored); err != nil {
		return "", closeSession(err)
	}
	_, portText, err := net.SplitHostPort(stored.Address)
	if err != nil {
		return "", closeSession(fmt.Errorf("NETWORK_TEST_SESSION_ADDRESS_INVALID: %w", err))
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port < 1 {
		return "", closeSession(fmt.Errorf("NETWORK_TEST_SESSION_ADDRESS_INVALID: %s", stored.Address))
	}
	if err := s.Authority.SetDeviceProxy(ctx, device, port); err != nil {
		return "", closeSession(err)
	}
	return session.SessionRef, nil
}
