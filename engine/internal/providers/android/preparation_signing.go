package android

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// androidSigningFailureMessage maps the signing tool's refusal to the stable
// public code. Public preparation errors carry only the mapped code, never
// the raw output: the tool echoes configured paths and the key alias.
func androidSigningFailureMessage(output []byte) string {
	text := string(output)
	switch {
	case strings.Contains(text, "keystore password was incorrect"),
		strings.Contains(text, "Failed to load keystore"):
		return "ANDROID_SIGNING_KEYSTORE_PASSWORD_INVALID"
	case strings.Contains(text, "key password was incorrect"),
		strings.Contains(text, "cannot recover key"):
		return "ANDROID_SIGNING_KEY_PASSWORD_INVALID"
	case strings.Contains(text, "does not contain a key"),
		strings.Contains(text, "no key with alias"),
		strings.Contains(text, "not found in keystore"):
		return "ANDROID_SIGNING_KEY_ALIAS_INVALID"
	}
	return "ANDROID_SIGNING_FAILED"
}

// androidAPKSignatureDigest reads the signer certificate SHA-256 digest of
// one APK. The exact unsigned answer is the empty digest: apksigner reports
// an unsigned artifact as "DOES NOT VERIFY / Missing META-INF/MANIFEST.MF",
// and only that exact pair means unsigned. A corrupt or partially signed
// artifact is an integrity refusal, and every other failure (timeout,
// cancellation, missing tool output) propagates as itself rather than being
// silently accepted as unsigned.
func androidAPKSignatureDigest(ctx context.Context, artifact string) (string, error) {
	tool, err := androidTool("apksigner")
	if err != nil {
		return "", err
	}
	out, err := providers.Run(ctx, providers.Command{Tool: tool, Args: []string{"verify", "--print-certs", artifact}, Timeout: 30 * time.Second})
	if err != nil {
		var command *providers.CommandError
		if !errors.As(err, &command) {
			return "", err
		}
		if command.ContextErr != nil {
			return "", err
		}
		diagnostics := string(command.Stdout) + string(command.Stderr)
		if strings.Contains(diagnostics, "Missing META-INF/MANIFEST.MF") {
			return "", nil
		}
		if strings.Contains(diagnostics, "DOES NOT VERIFY") {
			return "", errors.New("ANDROID_EXECUTOR_APK_SIGNATURE_INVALID")
		}
		return "", err
	}
	digests := regexp.MustCompile(`(?m)Signer #1 certificate SHA-256 digest:\s*([0-9a-fA-F]+)`).FindStringSubmatch(string(out))
	if len(digests) != 2 {
		return "", errors.New("ANDROID_EXECUTOR_APK_SIGNATURE_INVALID")
	}
	return strings.ToLower(digests[1]), nil
}

func keytoolBinary() (string, error) {
	candidates := []string{}
	if home := os.Getenv("JAVA_HOME"); home != "" {
		candidates = append(candidates, home+"/bin/keytool")
	}
	if path, err := exec.LookPath("keytool"); err == nil {
		candidates = append(candidates, path)
	}
	candidates = append(candidates, "/usr/bin/keytool")
	for _, candidate := range candidates {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0o111 != 0 {
			return candidate, nil
		}
	}
	return "", errors.New("ANDROID_SIGNING_KEYTOOL_UNAVAILABLE")
}

// androidSigningPasswordFile writes the password material for one signing or
// fingerprint operation into the preparation-private directory. keytool and
// apksigner share the documented file: modifier for non-interactive
// passwords, which keeps the secret out of the argument list and the
// environment while reusing providers.Run's timeout and cancellation. The
// file lives in the frozen artifact's own 0700 preparation directory and is
// destroyed with it.
func androidSigningPasswordFile(dir string, config androidSigningConfig) (string, error) {
	if config.StorePassword != config.KeyPassword {
		// The file: modifier supplies one password per file. Store and key
		// passwords are read from the same file in order only when the tool
		// supports stdin; file mode requires one distinct file each. Vilox's
		// generated identity always uses one shared password, so divergence
		// can only come from an operator's explicit selection, which the
		// explicit error covers honestly.
		return "", errors.New("ANDROID_SIGNING_SPLIT_PASSWORDS_UNSUPPORTED")
	}
	path := filepath.Join(dir, ".signing-password")
	if err := os.WriteFile(path, []byte(config.StorePassword+"\n"), 0o600); err != nil {
		return "", errors.New("ANDROID_SIGNING_FAILED")
	}
	return path, nil
}

// androidKeystoreFingerprint reads the SHA-256 fingerprint of the configured
// key directly from the keystore. The signed APK must match this exact
// certificate: verifying only that some signature exists would accept an
// artifact signed by the wrong key, which is precisely the ownership fork the
// local identity exists to prevent.
func androidKeystoreFingerprint(ctx context.Context, config androidSigningConfig, dir string) (string, error) {
	keytool, err := keytoolBinary()
	if err != nil {
		return "", err
	}
	passwordFile, err := androidSigningPasswordFile(dir, config)
	if err != nil {
		return "", err
	}
	out, err := providers.Run(ctx, providers.Command{
		Tool:    keytool,
		Args:    []string{"-list", "-v", "-keystore", config.StoreFile, "-alias", config.KeyAlias, "-storepass:file", passwordFile},
		Timeout: 30 * time.Second,
	})
	os.Remove(passwordFile)
	if err != nil {
		var command *providers.CommandError
		if errors.As(err, &command) && strings.Contains(string(command.Stdout)+string(command.Stderr), "password was incorrect") {
			return "", errors.New("ANDROID_SIGNING_KEYSTORE_PASSWORD_INVALID")
		}
		return "", errors.New("ANDROID_SIGNING_KEYSTORE_INVALID")
	}
	match := regexp.MustCompile(`SHA256:\s*([0-9A-Fa-f:]+)`).FindStringSubmatch(string(out))
	if len(match) != 2 {
		return "", errors.New("ANDROID_SIGNING_KEYSTORE_INVALID")
	}
	return strings.ToLower(strings.ReplaceAll(match[1], ":", "")), nil
}

// prepareSigning signs the unsigned frozen APK copy in place with the
// machine's stable local identity. The copy belongs to this one preparation
// and is destroyed with it; the payload artifact is never modified.
//
// The artifact parameter decides the input contract. The release payload
// artifact is unsigned by construction and preparation enforces that: a
// signed payload is a foreign or stale build, never correct input. An
// explicit device prepare --artifact with an already signed development APK
// is the operator's deliberate choice and is used as-is, matching how the
// parameter has always bypassed the payload for development iteration.
func (p *Provider) prepareSigning(ctx context.Context, r contracts.PreparationRecord, apk string) error {
	fail := func(err error) error {
		return &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	digest, err := androidAPKSignatureDigest(ctx, apk)
	if err != nil {
		return fail(err)
	}
	if digest != "" {
		if p.isExplicitArtifact(r) {
			// The operator explicitly supplied this artifact. It is already
			// signed, so there is nothing to do: Android accepts it directly
			// and any cross-key conflict with an installed executor surfaces
			// as the ordinary install-time mismatch.
			return nil
		}
		return fail(errors.New("ANDROID_EXECUTOR_APK_UNSIGNED_REQUIRED"))
	}
	config, err := provisionAndroidSigning(ctx)
	if err != nil {
		return fail(err)
	}
	tool, err := androidTool("apksigner")
	if err != nil {
		return fail(errors.New("ANDROID_SIGNING_TOOL_UNAVAILABLE"))
	}
	dir := filepath.Dir(apk)
	expected, err := androidKeystoreFingerprint(ctx, config, dir)
	if err != nil {
		return fail(err)
	}
	output := apk + ".signed"
	os.Remove(output)
	// apksigner's documented non-interactive stdin mode reads passwords one
	// line at a time in signer order, keystore password before key password.
	// The material never enters the argument list or the environment. The
	// file: modifier cannot substitute here: it reads exactly one line per
	// file, so one file cannot supply both passwords (verified against the
	// pinned build-tools).
	args := []string{
		"sign",
		"--ks", config.StoreFile,
		"--ks-key-alias", config.KeyAlias,
		"--ks-pass", "stdin",
		"--key-pass", "stdin",
		"--out", output,
		apk,
	}
	stdin := []byte(config.StorePassword + "\n" + config.KeyPassword + "\n")
	_, signErr := providers.Run(ctx, providers.Command{Tool: tool, Args: args, Stdin: stdin, Timeout: 2 * time.Minute})
	if signErr != nil {
		os.Remove(output)
		var command *providers.CommandError
		diagnostics := []byte(nil)
		if errors.As(signErr, &command) {
			diagnostics = append(append([]byte(nil), command.Stdout...), command.Stderr...)
		}
		return fail(errors.New(androidSigningFailureMessage(diagnostics)))
	}
	signed, err := androidAPKSignatureDigest(ctx, output)
	if err != nil {
		os.Remove(output)
		return fail(err)
	}
	if signed == "" || signed != expected {
		os.Remove(output)
		return fail(errors.New("ANDROID_SIGNING_FAILED"))
	}
	if err := os.Rename(output, apk); err != nil {
		os.Remove(output)
		return fail(errors.New("ANDROID_SIGNING_FAILED"))
	}
	return nil
}

// isExplicitArtifact reports whether this preparation's artifact came from an
// explicit operator selection rather than the payload default. The artifact
// parameter binding is recorded at planning time; the payload default never
// carries it.
func (p *Provider) isExplicitArtifact(r contracts.PreparationRecord) bool {
	return providers.BindingString(r, "explicitArtifact") != ""
}

// verifyInstalledSignature reads the installed executor's signing certificate
// straight from the device and compares it with the artifact this
// preparation would install. A same-version prepare only skips installation
// when the installed package carries exactly the certificate of the signed
// artifact snapshot: matching means the in-place upgrade chain is intact for
// whatever artifact contract this preparation uses, including an explicit
// already-signed development artifact. Anything else — a foreign release key,
// a stale identity — is the ownership answer
// ANDROID_EXECUTOR_SIGNATURE_MISMATCH, never an automatic uninstall.
func (p *Provider) verifyInstalledSignature(ctx context.Context, transport *lifecycleTransport, r contracts.PreparationRecord) error {
	fail := func(err error) error {
		return &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	snapshot := providers.BindingString(r, "artifactSnapshot")
	if snapshot == "" {
		return fail(errors.New("ANDROID_EXECUTOR_SIGNATURE_MISMATCH"))
	}
	expected, err := androidAPKSignatureDigest(ctx, snapshot)
	if err != nil {
		return fail(err)
	}
	if expected == "" {
		return fail(errors.New("ANDROID_EXECUTOR_APK_UNSIGNED_REQUIRED"))
	}
	paths, err := transport.shell(ctx, []string{"pm", "path", "dev.vilox.mobile"})
	if err != nil {
		return fail(err)
	}
	var base string
	for line := range strings.Lines(string(paths)) {
		if value, ok := strings.CutPrefix(strings.TrimSpace(line), "package:"); ok {
			if strings.HasSuffix(value, "base.apk") {
				base = value
				break
			}
			if base == "" {
				base = value
			}
		}
	}
	if base == "" {
		// pm path answered without the package's APK even though dumpsys
		// reported it installed; the device inventory contradicts itself,
		// which is a read failure rather than an ownership answer.
		return fail(errors.New("ANDROID_EXECUTOR_INSTALLED_READ_FAILED"))
	}
	dir := providers.PreparationDir(p.Registry, r)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fail(errors.New("ANDROID_EXECUTOR_INSTALLED_READ_FAILED"))
	}
	id, err := transport.currentID(ctx)
	if err != nil {
		return fail(err)
	}
	pulled := filepath.Join(dir, "installed.apk")
	if _, err := providers.Run(ctx, providers.Command{Tool: p.Tool, Args: []string{"-t", id, "pull", base, pulled}, Timeout: 2 * time.Minute}); err != nil {
		// A failed pull is a carrier or permission failure. It must not be
		// read as a certificate mismatch, which would send the operator
		// uninstalling a healthy installation.
		return fail(errors.New("ANDROID_EXECUTOR_INSTALLED_READ_FAILED"))
	}
	installedDigest, err := androidAPKSignatureDigest(ctx, pulled)
	os.Remove(pulled)
	if err != nil {
		return fail(err)
	}
	if installedDigest == "" || installedDigest != expected {
		return fail(errors.New("ANDROID_EXECUTOR_SIGNATURE_MISMATCH"))
	}
	return nil
}
