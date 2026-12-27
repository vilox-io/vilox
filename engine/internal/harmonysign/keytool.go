package harmonysign

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
)

// keyToolchain locates the Java keytool needed to mint the debug keystore and
// CSR. DevEco's bundled JBR is preferred because the operator who installs
// HarmonyOS SDK material almost always has it; the system JDK is an equally
// valid keytool.
func keyToolchain() (string, error) {
	candidates := []string{}
	if home := os.Getenv("DEVECO_HOME"); home != "" {
		candidates = append(candidates, filepath.Join(home, "jbr", "Contents", "Home", "bin", "keytool"))
		candidates = append(candidates, filepath.Join(home, "jbr", "bin", "keytool"))
	}
	candidates = append(candidates,
		"/Applications/DevEco-Studio.app/Contents/jbr/Contents/Home/bin/keytool",
		"/Applications/DevEco-Studio.app/Contents/jbr/bin/keytool",
	)
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			return candidate, nil
		}
	}
	if path, err := exec.LookPath("keytool"); err == nil {
		return path, nil
	}
	return "", errors.New("HARMONY_AUTOSIGN_KEYTOOL_UNAVAILABLE")
}

func runKeytool(ctx context.Context, keytool string, args ...string) error {
	command := exec.CommandContext(ctx, keytool, args...)
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("HARMONY_AUTOSIGN_KEYTOOL_FAILED: %w", err)
	}
	return nil
}

// The caller supplies a fresh private directory. Keep the password out of
// command arguments for both creation and later CSR requests.
func generateKeypair(ctx context.Context, keytool, keystorePath, passwordPath string) error {
	return runKeytool(ctx, keytool,
		"-genkeypair",
		"-alias", keyAlias,
		"-keyalg", "EC",
		"-keysize", "256",
		"-validity", "9125",
		"-keystore", keystorePath,
		"-storepass:file", passwordPath,
		"-dname", "CN=DebugKey,OU=,O=,L=,ST=,C=",
		"-storetype", "pkcs12",
	)
}

// generateCSR writes the certificate-signing request for the keystore's key
// and returns its PEM text for upload.
func generateCSR(ctx context.Context, keytool, keystorePath, passwordPath, csrPath string) (string, error) {
	if err := runKeytool(ctx, keytool,
		"-certreq",
		"-alias", keyAlias,
		"-keystore", keystorePath,
		"-storepass:file", passwordPath,
		"-file", csrPath,
		"-sigalg", keyAlgorithm,
	); err != nil {
		return "", err
	}
	raw, err := os.ReadFile(csrPath)
	if err != nil {
		return "", err
	}
	return string(raw), nil
}
