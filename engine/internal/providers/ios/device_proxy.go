package ios

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"os"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, address string) error {
	// iOS routes the Lab app explicitly; there is no command-line system proxy.
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	return nil
}

func (p *Provider) InstallHostCA(ctx context.Context, d contracts.Device, caPEM []byte) error {
	block, _ := pem.Decode(caPEM)
	if block == nil {
		return errors.New("HOST_CA_INVALID")
	}
	if _, err := x509.ParseCertificate(block.Bytes); err != nil {
		return errors.New("HOST_CA_INVALID")
	}

	if d.Kind != "simulator" {
		return errors.New("IOS_CA_PROFILE_INSTALL_REQUIRED")
	}

	tmp, err := os.CreateTemp("", "vilox-ca-*")
	if err != nil {
		return err
	}
	tmpPath := tmp.Name()
	defer os.Remove(tmpPath)
	if _, err := tmp.Write(caPEM); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}

	_, err = providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"simctl", "keychain", d.DebugTarget, "add-root-cert", tmpPath},
		Timeout: 30 * time.Second,
	})
	return err
}
