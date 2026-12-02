package android

import (
	"context"
	"crypto/md5"
	"crypto/x509"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"dev.vilox/engine/internal/contracts"
	"dev.vilox/engine/internal/providers"
)

func (p *Provider) SetDeviceProxy(ctx context.Context, d contracts.Device, devicePort int) error {
	proxy := fmt.Sprintf("127.0.0.1:%d", devicePort)
	if _, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "put", "global", "http_proxy", proxy},
		Timeout: 10 * time.Second,
	}); err != nil {
		return err
	}
	raw, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "get", "global", "http_proxy"},
		Timeout: 10 * time.Second,
	})
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(raw)) != proxy {
		return errors.New("ANDROID_PROXY_NOT_APPLIED")
	}
	return nil
}

func (p *Provider) ClearDeviceProxy(ctx context.Context, d contracts.Device) error {
	_, err := providers.Run(ctx, providers.Command{
		Tool:    p.Tool,
		Args:    []string{"-s", d.DebugTarget, "shell", "settings", "put", "global", "http_proxy", ":0"},
		Timeout: 10 * time.Second,
	})
	return err
}

func androidCAName(cert *x509.Certificate) string {
	sum := md5.Sum(cert.RawSubject)
	return fmt.Sprintf("%08x.0", binary.LittleEndian.Uint32(sum[:4]))
}

func (p *Provider) InstallHostCA(ctx context.Context, d contracts.Device, caPEM []byte) error {
	block, _ := pem.Decode(caPEM)
	if block == nil {
		return errors.New("HOST_CA_INVALID")
	}
	cert, err := x509.ParseCertificate(block.Bytes)
	if err != nil {
		return errors.New("HOST_CA_INVALID")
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

	run := func(args ...string) error {
		_, err := providers.Run(ctx, providers.Command{
			Tool:    p.Tool,
			Args:    append([]string{"-s", d.DebugTarget}, args...),
			Timeout: 30 * time.Second,
		})
		return err
	}

	if d.Kind != "simulator" {
		if err := run("push", tmpPath, "/sdcard/Download/vilox-ca.crt"); err != nil {
			return err
		}
		return errors.New("ANDROID_CA_USER_INSTALL_REQUIRED")
	}

	if err := run("root"); err != nil {
		return err
	}
	if err := run("wait-for-device"); err != nil {
		return err
	}
	if err := run("push", tmpPath, "/data/local/tmp/vilox-ca.pem"); err != nil {
		return err
	}
	if err := run("shell", "mkdir", "-p", "/data/misc/user/0/cacerts-added"); err != nil {
		return err
	}
	name := androidCAName(cert)
	targetPath := "/data/misc/user/0/cacerts-added/" + name
	if err := run("shell", "cp", "/data/local/tmp/vilox-ca.pem", targetPath); err != nil {
		return err
	}
	if err := run("shell", "chmod", "644", targetPath); err != nil {
		return err
	}
	return run("shell", "chown", "system:system", targetPath)
}
