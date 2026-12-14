package harmony

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/vilox-io/vilox/engine/contracts"
	"github.com/vilox-io/vilox/engine/internal/providers"
)

// DevEco stores signing passwords encrypted inside its build profile, keyed
// by material under the ohos config directory. Vilox accepts either plaintext
// passwords or the DevEco-encrypted hex form; the encrypted form is decoded
// in memory the same way hvigor's decipher utility does, never persisted.
var harmonyDecipherComponent = []byte{49, 243, 9, 115, 214, 175, 91, 184, 211, 190, 177, 88, 101, 131, 192, 119}

func xorBytes(left, right []byte) ([]byte, error) {
	if len(left) != len(right) {
		return nil, errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
	}
	out := make([]byte, len(left))
	for index := range left {
		out[index] = left[index] ^ right[index]
	}
	return out, nil
}

func readSingleMaterialFile(dir string) ([]byte, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
	}
	names := []string{}
	for _, entry := range entries {
		if entry.Name() != ".DS_Store" {
			names = append(names, entry.Name())
		}
	}
	if len(names) != 1 {
		return nil, errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
	}
	return os.ReadFile(filepath.Join(dir, names[0]))
}

func decipherGCM(key, data []byte) ([]byte, error) {
	// Layout: [ciphertext+tag length:4][iv][ciphertext][tag:16]. The declared
	// length covers ciphertext and tag together; iv occupies what remains.
	if len(data) < 4+12+16+1 {
		return nil, errors.New("HARMONY_SIGNING_PASSWORD_INVALID")
	}
	declared := int(binary.BigEndian.Uint32(data[:4]))
	ivLength := len(data) - 4 - declared
	if declared < 16+1 || ivLength < 12 || 4+ivLength+declared != len(data) {
		return nil, errors.New("HARMONY_SIGNING_PASSWORD_INVALID")
	}
	iv := data[4 : 4+ivLength]
	sealed := data[4+ivLength:]
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errors.New("HARMONY_SIGNING_PASSWORD_INVALID")
	}
	gcm, err := cipher.NewGCMWithNonceSize(block, len(iv))
	if err != nil {
		return nil, errors.New("HARMONY_SIGNING_PASSWORD_INVALID")
	}
	plain, err := gcm.Open(nil, iv, sealed, nil)
	if err != nil {
		return nil, errors.New("HARMONY_SIGNING_PASSWORD_INVALID")
	}
	return plain, nil
}

// harmonyDecryptDevEcoPassword decodes one DevEco-encrypted password. The
// derivation follows hvigor exactly: xor-fold the three fd components with
// the fixed component, PBKDF2 against the ac salt for the root key, decrypt
// the ce work key, then decrypt the password ciphertext. Any structural
// deviation is the invalid answer, never a partial decode.
func harmonyDecryptDevEcoPassword(materialDir, encryptedHex string) (string, error) {
	if len(encryptedHex) < 32 || len(encryptedHex)%2 != 0 {
		return "", errors.New("HARMONY_SIGNING_PASSWORD_INVALID")
	}
	fdDir := filepath.Join(materialDir, "fd")
	fdEntries, err := os.ReadDir(fdDir)
	if err != nil {
		return "", errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
	}
	subs := []string{}
	for _, entry := range fdEntries {
		if entry.IsDir() && entry.Name() != ".DS_Store" {
			subs = append(subs, entry.Name())
		}
	}
	if len(subs) != 3 {
		return "", errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
	}
	parts := [][]byte{}
	for _, sub := range subs {
		part, err := readSingleMaterialFile(filepath.Join(fdDir, sub))
		if err != nil {
			return "", err
		}
		if len(part) != 16 {
			return "", errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
		}
		parts = append(parts, part)
	}
	parts = append(parts, append([]byte(nil), harmonyDecipherComponent...))
	folded, err := xorBytes(parts[0], parts[1])
	if err != nil {
		return "", err
	}
	for _, part := range parts[2:] {
		folded, err = xorBytes(folded, part)
		if err != nil {
			return "", err
		}
	}
	salt, err := readSingleMaterialFile(filepath.Join(materialDir, "ac"))
	if err != nil {
		return "", err
	}
	work, err := readSingleMaterialFile(filepath.Join(materialDir, "ce"))
	if err != nil {
		return "", err
	}
	// hvigor derives the root key from the xor-folded bytes after passing them
	// through a lossy UTF-8 encode/decode round trip (its Buffer.toString()
	// password input). Decoding must reproduce exactly that byte sequence:
	// invalid UTF-8 positions become the replacement character encoding.
	rootKey, err := pbkdf2.Key(sha256.New, lossyUTF8RoundTrip(folded), salt, 10000, 16)
	if err != nil {
		return "", errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
	}
	workKey, err := decipherGCM(rootKey, work)
	if err != nil {
		return "", err
	}
	ciphertext, err := hex.DecodeString(encryptedHex)
	if err != nil {
		return "", errors.New("HARMONY_SIGNING_PASSWORD_INVALID")
	}
	plain, err := decipherGCM(workKey, ciphertext)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

// harmonySigningPassword resolves one configured password value: plaintext is
// used as-is; the DevEco-encrypted hex form is decoded against the material
// directory the config names. Short plaintext like "123456" is unambiguous
// because encrypted values are always long hex.
func harmonySigningPassword(value, materialDir string) (string, error) {
	if len(value) < 32 || !isHexString(value) {
		return value, nil
	}
	if materialDir == "" {
		return "", errors.New("HARMONY_SIGNING_MATERIAL_INVALID")
	}
	return harmonyDecryptDevEcoPassword(materialDir, value)
}

func isHexString(value string) bool {
	for _, r := range value {
		if !(r >= '0' && r <= '9' || r >= 'a' && r <= 'f' || r >= 'A' && r <= 'F') {
			return false
		}
	}
	return len(value) > 0
}

// lossyUTF8RoundTrip reproduces the byte sequence JavaScript's
// Buffer.toString() produces for arbitrary bytes: valid UTF-8 sequences pass
// through unchanged, and every invalid byte becomes the UTF-8 replacement
// character EF BF BD. DevEco's password derivation includes this exact lossy
// step because hvigor feeds the xor-folded bytes into PBKDF2 as a string.
func lossyUTF8RoundTrip(data []byte) string {
	var out []byte
	for index := 0; index < len(data); {
		size := utf8SequenceLength(data[index])
		if size > 0 && index+size <= len(data) && utf8ValidSequence(data[index:index+size]) {
			out = append(out, data[index:index+size]...)
			index += size
			continue
		}
		out = append(out, 0xEF, 0xBF, 0xBD)
		index++
	}
	return string(out)
}

func utf8SequenceLength(first byte) int {
	switch {
	case first < 0x80:
		return 1
	case first >= 0xC2 && first <= 0xDF:
		return 2
	case first >= 0xE0 && first <= 0xEF:
		return 3
	case first >= 0xF0 && first <= 0xF4:
		return 4
	}
	return 0
}

func utf8ValidSequence(sequence []byte) bool {
	for _, b := range sequence[1:] {
		if b < 0x80 || b > 0xBF {
			return false
		}
	}
	switch sequence[0] {
	case 0xE0:
		return sequence[1] >= 0xA0
	case 0xED:
		return sequence[1] <= 0x9F
	case 0xF0:
		return sequence[1] >= 0x90
	case 0xF4:
		return sequence[1] <= 0x8F
	}
	return true
}

// hapIsSigned reports whether one HAP carries the signature block
// hap-sign-tool writes during sign-app: the tagged block named
// "<hap sign block>" prepended to the zip central directory. Unsigned builds
// never contain it.
func hapIsSigned(path string) bool {
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) < 22 {
		return false
	}
	return bytes.Contains(raw, []byte("<hap sign block>"))
}

// harmonyProfileDocument is the verification output shape of hap-sign-tool
// verify-profile. Only the fields preparation validates are decoded.
type harmonyProfileDocument struct {
	VerifiedPassed bool   `json:"verifiedPassed"`
	Message        string `json:"message"`
	Content        struct {
		Type     string `json:"type"`
		Validity struct {
			NotBefore int64 `json:"not-before"`
			NotAfter  int64 `json:"not-after"`
		} `json:"validity"`
		BundleInfo struct {
			BundleName             string `json:"bundle-name"`
			DevelopmentCertificate string `json:"development-certificate"`
		} `json:"bundle-info"`
		DebugInfo struct {
			DeviceIDs []string `json:"device-ids"`
		} `json:"debug-info"`
	} `json:"content"`
}

// verifyProfileJSON runs verify-profile and decodes exactly one JSON object
// from the tool output. The tool prints INFO log lines around the document;
// the object itself is self-delimiting for a strict decoder.
func verifyProfileJSON(output []byte) (harmonyProfileDocument, error) {
	var document harmonyProfileDocument
	start := bytes.IndexByte(output, '{')
	if start < 0 {
		return document, errors.New("HARMONY_SIGNING_PROFILE_VERIFY_FAILED")
	}
	decoder := json.NewDecoder(bytes.NewReader(output[start:]))
	if err := decoder.Decode(&document); err != nil {
		return document, errors.New("HARMONY_SIGNING_PROFILE_VERIFY_FAILED")
	}
	return document, nil
}

// validateHarmonySigningProfile checks the operator's debug profile against
// this executor and this device before any signing runs: the profile must
// verify as a signed HarmonyOS debug profile, must authorize exactly the
// executor bundle, must cover the target device UDID, and must be unexpired.
func validateHarmonySigningProfile(document harmonyProfileDocument, bundle, udid string) error {
	if !document.VerifiedPassed {
		return errors.New("HARMONY_SIGNING_PROFILE_INVALID")
	}
	if document.Content.Type != "debug" {
		return errors.New("HARMONY_SIGNING_PROFILE_TYPE_INVALID")
	}
	if document.Content.BundleInfo.BundleName != bundle {
		return errors.New("HARMONY_SIGNING_PROFILE_BUNDLE_MISMATCH")
	}
	if len(document.Content.DebugInfo.DeviceIDs) == 0 {
		return errors.New("HARMONY_SIGNING_PROFILE_DEVICE_NOT_COVERED")
	}
	covered := false
	for _, id := range document.Content.DebugInfo.DeviceIDs {
		if strings.EqualFold(id, udid) {
			covered = true
			break
		}
	}
	if !covered {
		return errors.New("HARMONY_SIGNING_PROFILE_DEVICE_NOT_COVERED")
	}
	now := time.Now().Unix()
	if document.Content.Validity.NotAfter <= now || document.Content.Validity.NotBefore > now {
		return errors.New("HARMONY_SIGNING_PROFILE_EXPIRED")
	}
	return nil
}

// harmonySigningCertificates decodes one DevEco certificate file. DevEco
// writes the Huawei chain as concatenated PEM blocks; every block must decode
// as a certificate because trailing or foreign material would make the leaf
// selection ambiguous.
func harmonySigningCertificates(raw []byte) ([]*x509.Certificate, error) {
	certificates := []*x509.Certificate{}
	rest := bytes.TrimSpace(raw)
	for len(rest) > 0 {
		block, remaining := pem.Decode(rest)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("HARMONY_SIGNING_CERT_INVALID")
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("HARMONY_SIGNING_CERT_INVALID")
		}
		certificates = append(certificates, certificate)
		rest = bytes.TrimSpace(remaining)
	}
	if len(certificates) == 0 {
		return nil, errors.New("HARMONY_SIGNING_CERT_INVALID")
	}
	return certificates, nil
}

// harmonyLeafCertificate selects the end-entity certificate from DevEco's
// chain. The file is ordered root, intermediate, leaf on current DevEco
// versions, but order is not the contract: the leaf is the one certificate no
// other certificate in the chain issues.
func harmonyLeafCertificate(certificates []*x509.Certificate) (*x509.Certificate, error) {
	leaves := []*x509.Certificate{}
	for index, certificate := range certificates {
		issuer := false
		for otherIndex, other := range certificates {
			if otherIndex != index && bytes.Equal(other.RawIssuer, certificate.RawSubject) {
				issuer = true
				break
			}
		}
		if !issuer {
			leaves = append(leaves, certificate)
		}
	}
	if len(leaves) != 1 {
		return nil, errors.New("HARMONY_SIGNING_CERT_INVALID")
	}
	return leaves[0], nil
}

// validateHarmonySigningCertificateMatch rejects the exact misconfiguration
// that produces an install-time untrusted-app rejection: the .cer selected in
// certPath signs the HAP, while the .p7b authorizes the different development
// certificate it embeds. hap-sign-tool does not enforce that pairing, so Vilox
// compares the cryptographic identities before signing. PEM formatting is not
// the identity; the parsed leaf certificate bytes are.
func validateHarmonySigningCertificateMatch(config providers.HarmonySigningConfig, document harmonyProfileDocument) error {
	if document.Content.BundleInfo.DevelopmentCertificate == "" {
		return errors.New("HARMONY_SIGNING_PROFILE_INVALID")
	}
	profileCertificates, err := harmonySigningCertificates([]byte(document.Content.BundleInfo.DevelopmentCertificate))
	if err != nil || len(profileCertificates) != 1 {
		return errors.New("HARMONY_SIGNING_PROFILE_INVALID")
	}
	raw, readErr := os.ReadFile(config.CertPath)
	if readErr != nil {
		return errors.New("HARMONY_SIGNING_CERT_INVALID")
	}
	certificates, err := harmonySigningCertificates(raw)
	if err != nil {
		return err
	}
	leaf, err := harmonyLeafCertificate(certificates)
	if err != nil {
		return err
	}
	if !bytes.Equal(leaf.Raw, profileCertificates[0].Raw) {
		return errors.New("HARMONY_SIGNING_CERT_PROFILE_MISMATCH")
	}
	return nil
}

// harmonySigningGuidance is the operator-actionable remediation for each
// signing failure. It is operator-authored configuration guidance, never
// tool output or secret material, so it is safe to surface as the public
// error detail while the stable code alone stays in the typed Code field.
func harmonySigningGuidance(err error) error {
	if err == nil {
		return nil
	}
	var guidance string
	switch err.Error() {
	case "HARMONY_SIGNING_CERT_PROFILE_MISMATCH":
		guidance = "the certificate in certPath signs the HAP, but the selected .p7b authorizes a different development certificate. In AppGallery Connect, apply for this bundle's debug profile using the same debug certificate as certPath; do not generate a new key and CSR in DevEco. Then import the new .p7b through the application signing entry, or point harmony.profiles at it in ~/.vilox/device-signing.json"
	case "HARMONY_SIGNING_PROFILE_NOT_CONFIGURED":
		guidance = "no debug profile is configured for this bundle. A HarmonyOS debug profile is per-bundle: register the bundle in AppGallery Connect, download its .p7b, and import it through the application signing entry or name it under harmony.profiles in ~/.vilox/device-signing.json"
	case "HARMONY_SIGNING_KEYSTORE_PASSWORD_INVALID":
		guidance = "the keystore password in ~/.vilox/device-signing.json does not match the .p12; correct storePassword"
	case "HARMONY_SIGNING_KEY_PASSWORD_INVALID":
		guidance = "the key password in ~/.vilox/device-signing.json does not match the key alias; correct keyPassword"
	case "HARMONY_SIGNING_PROFILE_INVALID":
		guidance = "the selected .p7b is invalid, expired, or does not cover this device UDID; reissue or update it in AppGallery Connect"
	case "HARMONY_SIGNING_CERT_INVALID":
		guidance = "the certificate at certPath is missing or unreadable; point certPath at the DevEco debug .cer in ~/.vilox/device-signing.json"
	default:
		return err
	}
	return &providers.CodedCause{Code: err.Error(), Cause: errors.New(guidance)}
}

// hapSignTool locates the OpenHarmony signing jar beside the discovered hdc:
// every OpenHarmony SDK ships both in the same toolchains directory, so the
// hdc resolution the engine already performs is the single source of truth.
// A configured hdc without its sibling sign tool means the SDK copy is
// incomplete, which is the explicit unavailable answer rather than a second
// discovery mechanism.
func (p *Provider) hapSignTool() (string, error) {
	if p.Tool == "" || filepath.Base(p.Tool) != "hdc" {
		return "", errors.New("HARMONY_SIGNING_TOOL_UNAVAILABLE")
	}
	candidate := filepath.Join(filepath.Dir(p.Tool), "lib", "hap-sign-tool.jar")
	info, err := os.Stat(candidate)
	if err != nil || !info.Mode().IsRegular() {
		return "", errors.New("HARMONY_SIGNING_TOOL_UNAVAILABLE")
	}
	return candidate, nil
}

func javaTool() (string, error) {
	devEcoJava := "/Applications/DevEco-Studio.app/Contents/jbr/Contents/Home/bin/java"
	if info, err := os.Stat(devEcoJava); err == nil && info.Mode().IsRegular() && info.Mode().Perm()&0111 != 0 {
		return devEcoJava, nil
	}
	if info, err := os.Stat("/usr/bin/java"); err == nil && info.Mode().IsRegular() {
		return "/usr/bin/java", nil
	}
	if path, err := exec.LookPath("java"); err == nil {
		return path, nil
	}
	return "", errors.New("HARMONY_SIGNING_JAVA_UNAVAILABLE")
}

// signingFailureMessage scans the signing tool's diagnostics for its exact
// refusal. Public preparation errors carry only the mapped code, never the
// raw output: the tool echoes configured paths and key aliases.
func signingFailureMessage(output []byte) string {
	for _, line := range strings.Split(string(output), "\n") {
		line = strings.TrimSpace(line)
		switch {
		case strings.Contains(line, "keystore password was incorrect"),
			strings.Contains(line, "Init keystore failed"),
			strings.Contains(line, "keystore password"):
			return "HARMONY_SIGNING_KEYSTORE_PASSWORD_INVALID"
		case strings.Contains(line, "key password was incorrect"),
			strings.Contains(line, "cannot recover key"),
			strings.Contains(line, "Get key failed"):
			return "HARMONY_SIGNING_KEY_PASSWORD_INVALID"
		case strings.Contains(line, "profile") && strings.Contains(strings.ToLower(line), "verify"):
			return "HARMONY_SIGNING_PROFILE_INVALID"
		}
	}
	return "HARMONY_SIGNING_FAILED"
}

// prepareSigning signs unsigned frozen HAP copies in place with the
// operator's local DevEco debug material. The signing invocation is the exact
// localSign command hvigor itself builds: hap-sign-tool accepts passwords
// only as command-line parameters or through an interactive terminal, and a
// terminal is never available to a background engine, so the documented
// non-interactive mode is the only correct invocation. The configuration
// file is mode 0600 user-local material, matching the DevEco build profile
// it replaces; the passwords never enter the repository, the payload, or any
// upload. The brief process-list exposure is the tool's documented boundary.
func (p *Provider) prepareSigning(ctx context.Context, r contracts.PreparationRecord, haps ...string) error {
	fail := func(err error) error {
		if coded := harmonySigningGuidance(err); coded != err {
			return &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: coded.(*providers.CodedCause).Cause}
		}
		return &providers.PrepareError{Code: err.Error(), BeforeEffect: true, Cause: err}
	}
	// HarmonyOS simulators install unsigned HAPs directly: Huawei documents
	// that signing is only required for physical-device debugging, and a
	// simulator accepts an unsigned package as-is. Requiring signing material
	// for a simulator would raise the bar above the platform itself, so the
	// whole signing step is physical-device only. Frozen copies are still
	// produced by the caller because installation consumes them either way.
	if r.BaseDevice.Kind == "simulator" {
		return nil
	}
	udid := strings.TrimPrefix(r.BaseDevice.PlatformIdentityRef, "harmony:")
	if !hardwareUDID.MatchString(udid) {
		return fail(errors.New("HARMONY_HARDWARE_IDENTITY_REQUIRED"))
	}
	unsigned := make([]string, 0, len(haps))
	for _, path := range haps {
		if !hapIsSigned(path) {
			unsigned = append(unsigned, path)
		}
	}
	if len(unsigned) == 0 {
		return nil
	}
	config, err := providers.LoadHarmonyExecutorSigningConfig()
	if err != nil {
		return fail(err)
	}
	bundle, err := hapIdentity(unsigned[0])
	if err != nil {
		return fail(errors.New("HARMONY_SIGNING_HAP_INVALID"))
	}
	if err := p.signHAPsWithConfig(ctx, config, bundle, udid, unsigned); err != nil {
		return fail(err)
	}
	return nil
}

func (p *Provider) ImportExecutorSigning(ctx context.Context, device contracts.Device, config providers.HarmonySigningConfig) error {
	if device.Platform != "harmony" || device.Kind != "physical" {
		return errors.New("HARMONY_SIGNING_PHYSICAL_DEVICE_REQUIRED")
	}
	udid := strings.TrimPrefix(device.PlatformIdentityRef, "harmony:")
	if !hardwareUDID.MatchString(udid) {
		return errors.New("HARMONY_HARDWARE_IDENTITY_REQUIRED")
	}
	config, err := providers.ValidateHarmonyExecutorSigningConfig(config)
	if err != nil {
		return err
	}
	bundle, err := hapIdentity(p.ExecutorArtifact)
	if err != nil {
		return errors.New("HARMONY_SIGNING_HAP_INVALID")
	}
	raw, err := os.ReadFile(p.ExecutorArtifact)
	if err != nil {
		return errors.New("HARMONY_SIGNING_HAP_INVALID")
	}
	dir, err := os.MkdirTemp("", "vilox-harmony-runner-sign-")
	if err != nil {
		return errors.New("HARMONY_SIGNING_FAILED")
	}
	defer os.RemoveAll(dir)
	copyPath := filepath.Join(dir, "runner.hap")
	if err := os.WriteFile(copyPath, raw, 0600); err != nil {
		return errors.New("HARMONY_SIGNING_FAILED")
	}
	if err := p.signHAPsWithConfig(ctx, config, bundle, udid, []string{copyPath}); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := providers.SaveHarmonyExecutorSigningConfig(config); err != nil {
		return errors.New("HARMONY_SIGNING_CONFIG_WRITE_FAILED")
	}
	return nil
}

// validateSigningMaterialForBundle verifies the selected .p7b against its
// exact bundle, this device's UDID, validity, and the certificate that will
// sign the HAP. It performs no signing write, so an application import can be
// validated without substituting the executor HAP for that application.
func validateSigningMaterialForBundle(ctx context.Context, java, tool string, config providers.HarmonySigningConfig, bundle, udid string) error {
	profile := config.ResolveProfile(bundle)
	if profile == "" {
		return errors.New("HARMONY_SIGNING_PROFILE_NOT_CONFIGURED")
	}
	verify, err := providers.Run(ctx, providers.Command{Tool: java, Args: []string{
		"-jar", tool, "verify-profile", "-inFile", profile}, Timeout: time.Minute})
	if err != nil {
		// A deadline or cancellation is the operator's environment answer, not
		// a profile defect; propagating it as PROFILE_INVALID would send the
		// operator debugging valid material. Only a genuine non-zero exit with
		// no context cause means the tool itself refused the profile.
		var command *providers.CommandError
		if errors.As(err, &command) && command.ContextErr != nil {
			return command
		}
		return errors.New("HARMONY_SIGNING_PROFILE_INVALID")
	}
	document, err := verifyProfileJSON(verify)
	if err != nil {
		return err
	}
	if err = validateHarmonySigningProfile(document, bundle, udid); err != nil {
		return err
	}
	return validateHarmonySigningCertificateMatch(config, document)
}

func (p *Provider) ImportAppSigning(ctx context.Context, device contracts.Device, bundle string, config providers.HarmonySigningConfig) error {
	if device.Platform != "harmony" || device.Kind != "physical" {
		return errors.New("HARMONY_SIGNING_PHYSICAL_DEVICE_REQUIRED")
	}
	udid := strings.TrimPrefix(device.PlatformIdentityRef, "harmony:")
	if !hardwareUDID.MatchString(udid) {
		return errors.New("HARMONY_HARDWARE_IDENTITY_REQUIRED")
	}
	config, err := providers.ValidateHarmonyAppSigningConfig(bundle, config)
	if err != nil {
		return err
	}
	tool, err := p.hapSignTool()
	if err != nil {
		return err
	}
	java, err := javaTool()
	if err != nil {
		return err
	}
	if err := validateSigningMaterialForBundle(ctx, java, tool, config, bundle, udid); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := providers.SaveHarmonyAppSigningConfig(bundle, config); err != nil {
		return errors.New("HARMONY_SIGNING_CONFIG_WRITE_FAILED")
	}
	return nil
}

// signHAPsWithConfig signs each unsigned HAP in place using the profile the
// configuration resolves for the HAP's own bundle. This is the shared signing
// engine for both executor preparation and application-under-test installs:
// the executor bundle resolves the operator's profile through the same
// per-bundle selection as any application, so nothing here hard-codes which
// bundle is being signed. The caller resolves the bundle once and every input
// must carry that same bundle, because a single profile cannot authorize two.
func (p *Provider) signHAPsWithConfig(ctx context.Context, config providers.HarmonySigningConfig, bundle, udid string, unsigned []string) error {
	profile := config.ResolveProfile(bundle)
	if profile == "" {
		// The application under test has no configured profile. This is the
		// explicit operator-actionable answer: a HarmonyOS debug profile is
		// per-bundle, so signing this application requires registering its
		// bundle in AppGallery Connect and configuring the resulting .p7b
		// through the application signing import or the legacy global document.
		return errors.New("HARMONY_SIGNING_PROFILE_NOT_CONFIGURED")
	}
	tool, err := p.hapSignTool()
	if err != nil {
		return err
	}
	java, err := javaTool()
	if err != nil {
		return err
	}
	if err := validateSigningMaterialForBundle(ctx, java, tool, config, bundle, udid); err != nil {
		return err
	}
	storePassword, err := harmonySigningPassword(config.StorePassword, config.MaterialDir)
	if err != nil {
		return err
	}
	keyPassword, err := harmonySigningPassword(config.KeyPassword, config.MaterialDir)
	if err != nil {
		return err
	}
	compatible := strconv.Itoa(compatibleAPIVersion(unsigned[0]))
	for _, input := range unsigned {
		manifest, err := hapMetadata(input)
		if err != nil || manifest.App.BundleName != bundle {
			return errors.New("HARMONY_SIGNING_HAP_INVALID")
		}
		output := input + ".signed"
		os.Remove(output)
		args := []string{"-jar", tool, "sign-app",
			"-mode", "localSign",
			"-keyAlias", config.KeyAlias,
			"-keyPwd", keyPassword,
			"-appCertFile", config.CertPath,
			"-profileFile", profile,
			"-inFile", input,
			"-signAlg", config.SignAlg,
			"-keystoreFile", config.StoreFile,
			"-keystorePwd", storePassword,
			"-outFile", output,
			"-compatibleVersion", compatible,
		}
		// Java reads the argument file from the pipe. The process list must not
		// contain the keystore or key password.
		var inputArgs strings.Builder
		escape := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "\t", `\t`, "\r", `\r`, "\n", `\n`)
		for _, arg := range args {
			inputArgs.WriteByte('"')
			inputArgs.WriteString(escape.Replace(arg))
			inputArgs.WriteString("\"\n")
		}
		_, signErr := providers.Run(ctx, providers.Command{
			Tool: java, Args: []string{"@/dev/stdin"}, Stdin: []byte(inputArgs.String()), Timeout: 2 * time.Minute,
		})
		if signErr != nil {
			var command *providers.CommandError
			diagnostics := []byte(nil)
			if errors.As(signErr, &command) {
				if command.ContextErr != nil {
					os.Remove(output)
					return command
				}
				diagnostics = append(command.Stdout, command.Stderr...)
			}
			os.Remove(output)
			return errors.New(signingFailureMessage(diagnostics))
		}
		info, statErr := os.Stat(output)
		if statErr != nil || !info.Mode().IsRegular() || info.Size() == 0 {
			os.Remove(output)
			return errors.New("HARMONY_SIGNING_FAILED")
		}
		if err = os.Rename(output, input); err != nil {
			os.Remove(output)
			return errors.New("HARMONY_SIGNING_FAILED")
		}
		if !hapIsSigned(input) {
			return errors.New("HARMONY_SIGNING_FAILED")
		}
	}
	return nil
}

// compatibleAPIVersion reads the HAP's minimum API requirement for the
// signing tool's mandatory compatibleVersion parameter. The executor targets
// the pinned OpenHarmony 26 SDK; its module.json records the requirement.
func compatibleAPIVersion(path string) int {
	manifest, err := hapMetadata(path)
	if err != nil || manifest.App.MinAPIVersion < 1 {
		return 12
	}
	minimum := manifest.App.MinAPIVersion
	if minimum >= 1000000 {
		minimum %= 1000
	}
	return minimum
}

// signArtifactForInstall prepares one application-under-test artifact for
// installation on its target device, returning the artifact path to install
// and a cleanup for any temporary copy it created. Simulators and already
// signed artifacts pass through unchanged. A physical device rejects an
// unsigned HAP outright, so an unsigned artifact is copied aside, signed with
// the profile the operator configured for that application's own bundle, and
// the signed copy is what gets installed. The original artifact is never
// mutated: it is workspace input, and the same unsigned artifact may need to
// be signed differently for another device or bundle selection later.
func (p *Provider) signArtifactForInstall(ctx context.Context, d contracts.Device, artifact string) (string, func(), error) {
	noop := func() {}
	if d.Kind == "simulator" {
		return artifact, noop, nil
	}
	if hapIsSigned(artifact) {
		return artifact, noop, nil
	}
	udid := strings.TrimPrefix(d.PlatformIdentityRef, "harmony:")
	if !hardwareUDID.MatchString(udid) {
		return "", noop, errors.New("HARMONY_HARDWARE_IDENTITY_REQUIRED")
	}
	bundle, err := hapIdentity(artifact)
	if err != nil {
		return "", noop, errors.New("HARMONY_SIGNING_HAP_INVALID")
	}
	config, err := providers.LoadHarmonyAppSigningConfig(bundle)
	if err != nil {
		return "", noop, err
	}
	raw, err := os.ReadFile(artifact)
	if err != nil {
		return "", noop, errors.New("HARMONY_SIGNING_HAP_INVALID")
	}
	dir, err := os.MkdirTemp("", "vilox-harmony-app-sign-")
	if err != nil {
		return "", noop, errors.New("HARMONY_SIGNING_FAILED")
	}
	cleanup := func() { os.RemoveAll(dir) }
	copyPath := filepath.Join(dir, "artifact.hap")
	if err := os.WriteFile(copyPath, raw, 0600); err != nil {
		cleanup()
		return "", noop, errors.New("HARMONY_SIGNING_FAILED")
	}
	if err := p.signHAPsWithConfig(ctx, config, bundle, udid, []string{copyPath}); err != nil {
		cleanup()
		return "", noop, err
	}
	return copyPath, cleanup, nil
}
