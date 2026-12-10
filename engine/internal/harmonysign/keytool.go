package harmonysign

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
	output, err := command.CombinedOutput()
	if err != nil {
		return fmt.Errorf("HARMONY_AUTOSIGN_KEYTOOL_FAILED: %s", strings.TrimSpace(string(output)))
	}
	return nil
}

// generateKeypair mints one EC P-256 debug keystore. The password is generated
// by the caller and stored only in the operator's own signing config — the
// keystore is debug-only by design (validity mirrors DevEco's 25 years).
func generateKeypair(ctx context.Context, keytool, keystorePath, password string) error {
	_ = os.Remove(keystorePath)
	return runKeytool(ctx, keytool,
		"-genkeypair",
		"-alias", keyAlias,
		"-keyalg", "EC",
		"-keysize", "256",
		"-validity", "9125",
		"-keystore", keystorePath,
		"-storepass", password,
		"-dname", "CN=DebugKey,OU=,O=,L=,ST=,C=",
		"-storetype", "pkcs12",
	)
}

// generateCSR writes the certificate-signing request for the keystore's key
// and returns its PEM text for upload.
func generateCSR(ctx context.Context, keytool, keystorePath, password, csrPath string) (string, error) {
	if err := runKeytool(ctx, keytool,
		"-certreq",
		"-alias", keyAlias,
		"-keystore", keystorePath,
		"-storepass", password,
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
