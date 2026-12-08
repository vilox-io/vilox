// Command release_sign is the small release-side counterpart to the Engine's
// ed25519 verifier. It has no runtime dependencies beyond the Go standard
// library and the PEM key supplied by the release pipeline.
package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"flag"
	"fmt"
	"os"
)

func loadKey(path string) (ed25519.PrivateKey, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("signing key is not PEM")
	}
	value, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, err
	}
	key, ok := value.(ed25519.PrivateKey)
	if !ok || len(key) != ed25519.PrivateKeySize {
		return nil, fmt.Errorf("signing key is not ed25519")
	}
	return key, nil
}

func identity(key ed25519.PrivateKey) map[string]string {
	public := key.Public().(ed25519.PublicKey)
	fingerprint := sha256.Sum256(public)
	return map[string]string{
		"publicKey":   base64.StdEncoding.EncodeToString(public),
		"fingerprint": hex.EncodeToString(fingerprint[:]),
	}
}

func publicKey(args []string) error {
	flags := flag.NewFlagSet("public-key", flag.ContinueOnError)
	keyPath := flags.String("key", "", "PKCS8 ed25519 private key")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *keyPath == "" {
		return fmt.Errorf("--key is required")
	}
	key, err := loadKey(*keyPath)
	if err != nil {
		return err
	}
	return json.NewEncoder(os.Stdout).Encode(identity(key))
}

func signMessage(args []string) error {
	flags := flag.NewFlagSet("sign", flag.ContinueOnError)
	keyPath := flags.String("key", "", "PKCS8 ed25519 private key")
	messagePath := flags.String("message", "", "message file")
	signaturePath := flags.String("signature", "", "raw signature output")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *keyPath == "" || *messagePath == "" || *signaturePath == "" {
		return fmt.Errorf("--key, --message and --signature are required")
	}
	key, err := loadKey(*keyPath)
	if err != nil {
		return err
	}
	message, err := os.ReadFile(*messagePath)
	if err != nil {
		return err
	}
	return os.WriteFile(*signaturePath, ed25519.Sign(key, message), 0600)
}

func keygen(args []string) error {
	flags := flag.NewFlagSet("keygen", flag.ContinueOnError)
	path := flags.String("output", "", "new PKCS8 private key")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *path == "" {
		return fmt.Errorf("--output is required")
	}
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	encoded, err := x509.MarshalPKCS8PrivateKey(private)
	if err != nil {
		return err
	}
	file, err := os.OpenFile(*path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	err = pem.Encode(file, &pem.Block{Type: "PRIVATE KEY", Bytes: encoded})
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	fingerprint := sha256.Sum256(public)
	return json.NewEncoder(os.Stdout).Encode(map[string]string{
		"publicKey":   base64.StdEncoding.EncodeToString(public),
		"fingerprint": hex.EncodeToString(fingerprint[:]),
		"key":         *path,
	})
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: release_sign {keygen|public-key|sign} ...")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "keygen":
		err = keygen(os.Args[2:])
	case "public-key":
		err = publicKey(os.Args[2:])
	case "sign":
		err = signMessage(os.Args[2:])
	default:
		err = fmt.Errorf("unknown action %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
