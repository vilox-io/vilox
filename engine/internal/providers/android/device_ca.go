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

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// Android reads trusted user CAs from a system partition that only root can
// write. A simulator image can be rooted through adb, so the CA is imported
// directly into the trust store; a physical device cannot, so the CA file is
// only delivered to Download for the user to install manually and the call
// reports installed=false.
func (p *Provider) InstallDeviceCA(ctx context.Context, d contracts.Device, caPath string) (bool, error) {
	if d.DebugTarget == "" {
		return false, errors.New("ANDROID_DEBUG_TARGET_REQUIRED")
	}
	if d.Kind != "simulator" {
		return false, p.adb(ctx, d, "push", caPath, "/sdcard/Download/vilox-ca.crt")
	}
	caPEM, err := os.ReadFile(caPath)
	if err != nil {
		return false, err
	}
	cert, err := parseCACert(caPEM)
	if err != nil {
		return false, err
	}
	if err := p.adb(ctx, d, "root"); err != nil {
		return false, err
	}
	if err := p.adb(ctx, d, "wait-for-device"); err != nil {
		return false, err
	}
	target := "/data/misc/user/0/cacerts-added/" + androidCAName(cert)
	remote, err := p.adbOutput(ctx, d, "shell", "cat", target)
	if err == nil && string(remote) == string(caPEM) {
		return true, nil
	}
	if err := p.adb(ctx, d, "push", caPath, "/data/local/tmp/vilox-ca.pem"); err != nil {
		return false, err
	}
	if err := p.adb(ctx, d, "shell", "mkdir", "-p", "/data/misc/user/0/cacerts-added"); err != nil {
		return false, err
	}
	for _, args := range [][]string{
		{"shell", "cp", "/data/local/tmp/vilox-ca.pem", target},
		{"shell", "chmod", "644", target},
		{"shell", "chown", "system:system", target},
	} {
		if err := p.adb(ctx, d, args...); err != nil {
			return false, err
		}
	}
	return true, nil
}

// DeviceCARequiresADBRestart reports whether importing the CA on this Android
// simulator must pass through adb root. The shell UID is the deciding fact:
// adb root restarts adbd only when the current shell is not already root.
func (p *Provider) DeviceCARequiresADBRestart(ctx context.Context, d contracts.Device) (bool, error) {
	if d.Platform != "android" || d.Kind != "simulator" {
		return false, nil
	}
	if d.DebugTarget == "" {
		return false, errors.New("ANDROID_DEBUG_TARGET_REQUIRED")
	}
	raw, err := p.adbOutput(ctx, d, "shell", "id", "-u")
	if err != nil {
		return false, err
	}
	uid := strings.TrimSpace(string(raw))
	if !canonicalDecimal(uid, 32, false) {
		return false, errors.New("ANDROID_SHELL_UID_INVALID")
	}
	return uid != "0", nil
}

func (p *Provider) adb(ctx context.Context, d contracts.Device, args ...string) error {
	full := append([]string{"-s", d.DebugTarget}, args...)
	_, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: full, Timeout: 30 * time.Second})
	return err
}

func (p *Provider) adbOutput(ctx context.Context, d contracts.Device, args ...string) ([]byte, error) {
	full := append([]string{"-s", d.DebugTarget}, args...)
	return providers.Run(ctx, providers.Command{Tool: p.Tool, Args: full, Timeout: 30 * time.Second})
}

func parseCACert(caPEM []byte) (*x509.Certificate, error) {
	block, _ := pem.Decode(caPEM)
	if block == nil {
		return nil, errors.New("ANDROID_CA_PEM_INVALID")
	}
	return x509.ParseCertificate(block.Bytes)
}

func androidCAName(cert *x509.Certificate) string {
	sum := md5.Sum(cert.RawSubject)
	return fmt.Sprintf("%08x.0", binary.LittleEndian.Uint32(sum[:4]))
}
