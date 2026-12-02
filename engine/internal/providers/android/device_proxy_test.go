package android

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/md5"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/binary"
	"fmt"
	"math/big"
	"regexp"
	"testing"
	"time"
)

func TestAndroidCAName(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	template := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Vilox CA"},
		NotBefore:             time.Unix(0, 0),
		NotAfter:              time.Unix(1, 0),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}

	tests := []struct {
		name string
		cert *x509.Certificate
	}{
		{name: "Vilox CA", cert: cert},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := androidCAName(tt.cert)
			if !regexp.MustCompile(`^[0-9a-f]{8}\.0$`).MatchString(got) {
				t.Fatalf("androidCAName() = %q, want %%08x.0 format", got)
			}
			sum := md5.Sum(tt.cert.RawSubject)
			want := fmt.Sprintf("%08x.0", binary.LittleEndian.Uint32(sum[:4]))
			if got != want {
				t.Fatalf("androidCAName() = %q, want %q", got, want)
			}
		})
	}
}
