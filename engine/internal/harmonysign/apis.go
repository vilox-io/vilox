package harmonysign

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/rsa"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"go.mozilla.org/pkcs7"
	pkcs12 "software.sslmate.com/src/go-pkcs12"
)

// teamID resolves the operator's own team; the signing APIs scope every write
// to it.
func teamID(ctx context.Context, client *agcClient) (string, error) {
	raw, err := client.get(ctx, apiUserTeam, "", nil)
	if err != nil {
		return "", err
	}
	var body struct {
		Teams []struct {
			ID wireID `json:"id"`
		} `json:"teams"`
	}
	if json.Unmarshal(raw, &body) != nil || len(body.Teams) == 0 {
		return "", errors.New("HARMONY_AUTOSIGN_TEAM_UNAVAILABLE")
	}
	return string(body.Teams[0].ID), nil
}

// wireID tolerates both shapes the AGC API has been observed serializing ids
// in — JSON strings and bare numbers. Only its string form is ever used.
type wireID string

func (w *wireID) UnmarshalJSON(raw []byte) error {
	if len(raw) == 0 || string(raw) == "null" {
		*w = ""
		return nil
	}
	if raw[0] == '"' {
		var text string
		if err := json.Unmarshal(raw, &text); err != nil {
			return err
		}
		*w = wireID(text)
		return nil
	}
	var number json.Number
	if err := json.Unmarshal(raw, &number); err != nil {
		return err
	}
	*w = wireID(number.String())
	return nil
}

type certEntry struct {
	CertName     string `json:"certName"`
	CertObjectID string `json:"certObjectId"`
	ID           wireID `json:"id"`
}

func certList(ctx context.Context, client *agcClient, team string) ([]certEntry, error) {
	// DevEco posts an empty body with only the JSON content type here; this is
	// deliberately not `{}` because the signing backend distinguishes them.
	raw, err := client.do(ctx, http.MethodPost, apiCertList, team, bytes.NewReader(nil), "application/json", nil)
	if err != nil {
		return nil, err
	}
	var body struct {
		CertList []certEntry `json:"certList"`
	}
	if json.Unmarshal(raw, &body) != nil {
		return nil, errors.New("HARMONY_AUTOSIGN_CERT_LIST_INVALID")
	}
	return body.CertList, nil
}

// addCertificate uploads the CSR for a debug certificate (certType=1).
func addCertificate(ctx context.Context, client *agcClient, team, csr, certName string) error {
	form := url.Values{
		"csr":      {csr},
		"certName": {certName},
		"certType": {"1"},
	}
	raw, err := client.postForm(ctx, apiCertAdd, team, form)
	if err != nil {
		return err
	}
	if !responseOK(raw) {
		return errors.New("HARMONY_AUTOSIGN_CERT_REJECTED")
	}
	return nil
}

type deviceEntry struct {
	ID   wireID `json:"id"`
	UDID string `json:"udid"`
}

func deviceList(ctx context.Context, client *agcClient, team string) ([]deviceEntry, error) {
	devices := []deviceEntry{}
	for start := 1; start <= 20; start++ {
		raw, err := client.get(ctx, apiDeviceList, team, url.Values{
			"encodeFlag": {"0"}, "start": {strconv.Itoa(start)}, "pageSize": {"100"},
		})
		if err != nil {
			return nil, err
		}
		var body struct {
			List       []deviceEntry `json:"list"`
			TotalCount int           `json:"totalCount"`
		}
		if json.Unmarshal(raw, &body) != nil {
			return nil, errors.New("HARMONY_AUTOSIGN_DEVICE_LIST_INVALID")
		}
		devices = append(devices, body.List...)
		if len(body.List) == 0 || len(devices) >= body.TotalCount {
			return devices, nil
		}
	}
	return nil, errors.New("HARMONY_AUTOSIGN_DEVICE_LIST_UNBOUNDED")
}

// registerDevice registers one UDID for debugging. A duplicate registration
// is the desired end state, so those business codes are treated as success.
func registerDevice(ctx context.Context, client *agcClient, team, udid string) error {
	payload := map[string]any{
		"deviceName": "vilox-device-" + udid[:8],
		"udid":       udid,
		"deviceType": deviceTypePhone,
	}
	raw, err := client.postJSON(ctx, apiDeviceAdd, team, payload)
	if err != nil {
		return err
	}
	var body struct {
		Code int `json:"code"`
		Ret  struct {
			Code int `json:"code"`
		} `json:"ret"`
	}
	if json.Unmarshal(raw, &body) != nil {
		if responseOK(raw) {
			return nil
		}
		return errors.New("HARMONY_AUTOSIGN_DEVICE_REGISTER_INVALID")
	}
	code := body.Code
	if code == 0 {
		code = body.Ret.Code
	}
	switch code {
	case 0, errDeviceDuplicate, errDeviceUDIDDuplicate:
		return nil
	default:
		return fmt.Errorf("HARMONY_AUTOSIGN_DEVICE_REGISTER_REJECTED: %d", code)
	}
}

func findDeviceID(ctx context.Context, client *agcClient, team, udid string) (string, error) {
	devices, err := deviceList(ctx, client, team)
	if err != nil {
		return "", err
	}
	for _, device := range devices {
		if strings.EqualFold(device.UDID, udid) {
			return string(device.ID), nil
		}
	}
	return "", errors.New("HARMONY_AUTOSIGN_DEVICE_NOT_FOUND")
}

// registeredUDIDs returns every UDID already registered on the account. A
// profile is issued for the union of this set and the operator's requested
// devices: re-running sign-setup with only a newly attached phone must not
// silently remove older phones from the replacement profile.
func registeredUDIDs(ctx context.Context, client *agcClient, team string) ([]string, error) {
	devices, err := deviceList(ctx, client, team)
	if err != nil {
		return nil, err
	}
	udids := make([]string, 0, len(devices))
	for _, device := range devices {
		if device.UDID != "" {
			udids = append(udids, strings.ToUpper(device.UDID))
		}
	}
	return udids, nil
}

// provisionResult carries the identifiers needed to download the profile file.
type provisionResult struct {
	FileURL string
	ID      string
}

// addTestProvision creates a debug profile (APL=normal) authorizing one
// bundle on the given devices with the given certificate.
func addTestProvision(ctx context.Context, client *agcClient, team, bundle string, certIDs, deviceIDs []string) (provisionResult, error) {
	body := map[string]any{
		"certList":          certIDs,
		"packageName":       bundle,
		"deviceList":        deviceIDs,
		"provisionName":     bundle,
		"aclPermissionList": []string{},
	}
	raw, err := client.postJSON(ctx, apiTestProvisionAdd, team, body)
	if err != nil {
		return provisionResult{}, err
	}
	if !responseOK(raw) {
		return provisionResult{}, errors.New("HARMONY_AUTOSIGN_PROVISION_REJECTED")
	}
	result, err := decodeProvisionResult(raw)
	if err != nil {
		return provisionResult{}, err
	}
	return result, nil
}

func publicKeyBytes(key any) ([]byte, error) {
	switch typed := key.(type) {
	case *ecdsa.PrivateKey:
		return x509.MarshalPKIXPublicKey(&typed.PublicKey)
	case *rsa.PrivateKey:
		return x509.MarshalPKIXPublicKey(&typed.PublicKey)
	default:
		return nil, errors.New("HARMONY_AUTOSIGN_KEYSTORE_KEY_UNSUPPORTED")
	}
}

// keystorePublicKey decodes the keystore only enough to identify the public
// key. The hash of these bytes is what binds the server-side certificate name
// to this exact local keypair.
func keystorePublicKey(keystorePath, password string) ([]byte, error) {
	pfx, err := os.ReadFile(keystorePath)
	if err != nil {
		return nil, err
	}
	key, _, err := pkcs12.Decode(pfx, password)
	if err != nil || key == nil {
		return nil, errors.New("HARMONY_AUTOSIGN_KEYSTORE_PARSE_FAILED")
	}
	return publicKeyBytes(key)
}

// provision response parsing accepts both shapes observed across the signing
// frontend: current responses nest the issued profile under provisionInfo,
// while older DevEco integrations consumed the same fields at top level.
func decodeProvisionResult(raw []byte) (provisionResult, error) {
	var decoded struct {
		ProvisionInfo *struct {
			ProvisionFileURL string `json:"provisionFileUrl"`
			ID               wireID `json:"id"`
		} `json:"provisionInfo"`
		ProvisionFileURL string `json:"provisionFileUrl"`
		ID               wireID `json:"id"`
	}
	if err := json.Unmarshal(raw, &decoded); err != nil {
		return provisionResult{}, err
	}
	fileURL := decoded.ProvisionFileURL
	id := string(decoded.ID)
	if decoded.ProvisionInfo != nil {
		if decoded.ProvisionInfo.ProvisionFileURL != "" {
			fileURL = decoded.ProvisionInfo.ProvisionFileURL
		}
		if decoded.ProvisionInfo.ID != "" {
			id = string(decoded.ProvisionInfo.ID)
		}
	}
	if fileURL == "" {
		return provisionResult{}, errors.New("HARMONY_AUTOSIGN_PROVISION_URL_MISSING")
	}
	return provisionResult{FileURL: fileURL, ID: id}, nil
}

// parseCertificateFile reads either one PEM certificate chain or a raw DER
// certificate and returns the end-entity leaf. Huawei's DevEco chain order is
// not a stable wire contract, so the leaf is the certificate no other block
// issues.
func parseCertificateLeaf(raw []byte) (*x509.Certificate, error) {
	certificates := []*x509.Certificate{}
	rest := bytes.TrimSpace(raw)
	if len(rest) == 0 {
		return nil, errors.New("HARMONY_AUTOSIGN_CERT_PARSE_FAILED")
	}
	if !bytes.HasPrefix(rest, []byte("-----BEGIN")) {
		certificate, err := x509.ParseCertificate(rest)
		if err != nil {
			return nil, errors.New("HARMONY_AUTOSIGN_CERT_PARSE_FAILED")
		}
		return certificate, nil
	}
	for len(rest) > 0 {
		block, remaining := pem.Decode(rest)
		if block == nil || block.Type != "CERTIFICATE" {
			return nil, errors.New("HARMONY_AUTOSIGN_CERT_PARSE_FAILED")
		}
		certificate, err := x509.ParseCertificate(block.Bytes)
		if err != nil {
			return nil, errors.New("HARMONY_AUTOSIGN_CERT_PARSE_FAILED")
		}
		certificates = append(certificates, certificate)
		rest = bytes.TrimSpace(remaining)
	}
	if len(certificates) == 0 {
		return nil, errors.New("HARMONY_AUTOSIGN_CERT_PARSE_FAILED")
	}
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
		return nil, errors.New("HARMONY_AUTOSIGN_CERT_PARSE_FAILED")
	}
	return leaves[0], nil
}

// Match the server certificate against the public key already decoded from
// the local store. The profile must authorize this exact leaf, even on renewal.
func validateDownloadedCertificate(publicKey []byte, certPath string) ([]byte, error) {
	raw, err := os.ReadFile(certPath)
	if err != nil {
		return nil, err
	}
	leaf, err := parseCertificateLeaf(raw)
	if err != nil {
		return nil, err
	}
	key, err := x509.MarshalPKIXPublicKey(leaf.PublicKey)
	if err != nil || !bytes.Equal(key, publicKey) {
		return nil, errors.New("HARMONY_AUTOSIGN_CERT_KEYSTORE_MISMATCH")
	}
	return leaf.Raw, nil
}

func verifiedProfileContent(raw []byte) ([]byte, error) {
	profile, err := pkcs7.Parse(raw)
	if err != nil || profile.Verify() != nil {
		return nil, errors.New("HARMONY_SIGNING_PROFILE_INVALID")
	}
	return profile.Content, nil
}

// Check the issued response before switching the shared selection. Device
// still performs its platform verification at preparation and install time.
func validateDownloadedProfile(path string, certificate []byte, bundle string, udids []string) error {
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	content, err := verifiedProfileContent(raw)
	if err != nil {
		return err
	}
	var profile struct {
		Type     string `json:"type"`
		Validity struct {
			NotBefore int64 `json:"not-before"`
			NotAfter  int64 `json:"not-after"`
		} `json:"validity"`
		Bundle struct {
			Name        string `json:"bundle-name"`
			Certificate string `json:"development-certificate"`
		} `json:"bundle-info"`
		Debug struct {
			Devices []string `json:"device-ids"`
		} `json:"debug-info"`
	}
	if json.Unmarshal(content, &profile) != nil || profile.Type != "debug" {
		return errors.New("HARMONY_SIGNING_PROFILE_INVALID")
	}
	if profile.Bundle.Name != bundle {
		return errors.New("HARMONY_SIGNING_PROFILE_BUNDLE_MISMATCH")
	}
	now := time.Now().Unix()
	if now < profile.Validity.NotBefore || now >= profile.Validity.NotAfter {
		return errors.New("HARMONY_SIGNING_PROFILE_EXPIRED")
	}
	block, rest := pem.Decode([]byte(profile.Bundle.Certificate))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 || !bytes.Equal(block.Bytes, certificate) {
		return errors.New("HARMONY_SIGNING_CERT_PROFILE_MISMATCH")
	}
	covered := map[string]bool{}
	for _, id := range profile.Debug.Devices {
		covered[strings.ToUpper(id)] = true
	}
	for _, id := range udids {
		if !covered[id] {
			return errors.New("HARMONY_SIGNING_PROFILE_DEVICE_NOT_COVERED")
		}
	}
	return nil
}

// deleteProvision mirrors DevEco: the remote profile record is removed after
// download because the downloaded file is what signs; the remote record would
// otherwise accumulate against the account cap on every re-issue.
func deleteProvision(ctx context.Context, client *agcClient, team, id string) error {
	if id == "" {
		return nil
	}
	_, err := client.deleteJSON(ctx, apiProvisionDelete+"?id="+url.QueryEscape(id), team, map[string]any{})
	return err
}

// downloadFile resolves the reapply redirect for a certificate object or
// profile file URL and saves the content. The redirect target is a signed
// object-storage URL that needs no auth headers.
func downloadFile(ctx context.Context, client *agcClient, team, sourceURL, savePath string) error {
	raw, err := client.postForm(ctx, apiReapplyURL, team, url.Values{"sourceUrls": {sourceURL}})
	if err != nil {
		return err
	}
	var body struct {
		UrlsInfo []struct {
			NewURL string `json:"newUrl"`
		} `json:"urlsInfo"`
	}
	if json.Unmarshal(raw, &body) != nil || len(body.UrlsInfo) == 0 || body.UrlsInfo[0].NewURL == "" {
		return errors.New("HARMONY_AUTOSIGN_DOWNLOAD_URL_MISSING")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, body.UrlsInfo[0].NewURL, nil)
	if err != nil {
		return err
	}
	resp, err := (&http.Client{Timeout: 30 * time.Second}).Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("HARMONY_AUTOSIGN_DOWNLOAD_REJECTED: status %d", resp.StatusCode)
	}
	const maxSize = 4 << 20
	content, err := io.ReadAll(io.LimitReader(resp.Body, maxSize+1))
	if err != nil {
		return err
	}
	if len(content) == 0 || len(content) > maxSize {
		return errors.New("HARMONY_AUTOSIGN_DOWNLOAD_SIZE_INVALID")
	}
	return os.WriteFile(savePath, content, 0600)
}
