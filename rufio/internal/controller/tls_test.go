package controller

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/jacobweinstock/registrar"
)

func TestTLSVerificationAppliesToConnectionsThatAskForIt(t *testing.T) {
	for name, tc := range map[string]struct {
		tls         TLSVerification
		insecureTLS bool
		want        bool
	}{
		"disabled":                     {tls: TLSVerification{}, want: false},
		"enabled":                      {tls: TLSVerification{Enabled: true}, want: true},
		"enabled, connection insecure": {tls: TLSVerification{Enabled: true}, insecureTLS: true, want: false},
	} {
		got := tc.tls.verify(&BMCOptions{insecureTLS: tc.insecureTLS})
		if got != tc.want {
			t.Errorf("%s: verify = %v, want %v", name, got, tc.want)
		}
	}
}

func TestLoadBMCRootCAsTrustsTheCAFile(t *testing.T) {
	caCert, caPEM, leaf := testCertificates(t)
	_ = caCert

	file := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(file, caPEM, 0o600); err != nil {
		t.Fatal(err)
	}

	pool, err := LoadBMCRootCAs(file)
	if err != nil {
		t.Fatalf("LoadBMCRootCAs: %v", err)
	}

	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool}); err != nil {
		t.Errorf("a certificate signed by the CA file does not verify: %v", err)
	}

	if _, err := LoadBMCRootCAs(filepath.Join(t.TempDir(), "missing.pem")); err == nil {
		t.Error("a missing CA file must be an error")
	}

	empty := filepath.Join(t.TempDir(), "empty.pem")
	if err := os.WriteFile(empty, []byte("not a certificate"), 0o600); err != nil {
		t.Fatal(err)
	}

	if _, err := LoadBMCRootCAs(empty); err == nil {
		t.Error("a CA file without certificates must be an error")
	}
}

func TestUnverifiedBMCIsReportedOncePerHost(t *testing.T) {
	var lines int
	log := funcr.New(func(_, _ string) { lines++ }, funcr.Options{})

	w := &tlsWarner{}
	w.warn(log, "10.0.0.1")
	w.warn(log, "10.0.0.1")
	w.warn(log, "10.0.0.2")
	w.warn(logr.Discard(), "10.0.0.2")

	if lines != 2 {
		t.Errorf("logged %d warnings, want one per host (2)", lines)
	}
}

// testCertificates returns a CA, its PEM, and a leaf certificate it signed.
func testCertificates(t *testing.T) (*x509.Certificate, []byte, *x509.Certificate) {
	t.Helper()

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	caTemplate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "bmc-ca"},
		NotBefore:             time.Now().Add(-time.Hour),
		NotAfter:              time.Now().Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}

	caDER, err := x509.CreateCertificate(rand.Reader, caTemplate, caTemplate, &caKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		t.Fatal(err)
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}

	leafDER, err := x509.CreateCertificate(rand.Reader, &x509.Certificate{
		SerialNumber: big.NewInt(2),
		Subject:      pkix.Name{CommonName: "bmc"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}

	leaf, err := x509.ParseCertificate(leafDER)
	if err != nil {
		t.Fatal(err)
	}

	return caCert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER}), leaf
}

func TestVerifiedDriversDropProvidersWithoutVerifiedTLS(t *testing.T) {
	drivers := registrar.Drivers{
		{Name: "gofish", Protocol: "redfish"},
		{Name: "supermicro", Protocol: "vendorapi"},
		{Name: "ipmitool", Protocol: "ipmi"},
		{Name: "ipmi", Protocol: "ipmi"},
		{Name: "IntelAMT", Protocol: "AMT"},
	}
	names := func(ds registrar.Drivers) []string {
		var out []string
		for _, d := range ds {
			out = append(out, d.Name)
		}
		return out
	}

	if got := names(verifiedDrivers(drivers, nil)); !slices.Equal(got, []string{"gofish", "supermicro"}) {
		t.Errorf("without a preferred order got %v, want only the TLS providers", got)
	}

	// Naming a provider in preferredOrder is choosing it, TLS or not.
	if got := names(verifiedDrivers(drivers, []string{"ipmi", "IntelAMT"})); !slices.Equal(got, []string{"gofish", "supermicro", "ipmitool", "ipmi", "IntelAMT"}) {
		t.Errorf("with IPMI and AMT named got %v, want them kept", got)
	}
}
