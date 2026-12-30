package x509gen

import (
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"testing"
	"time"
)

func TestSignSelfSignsAndChains(t *testing.T) {
	now := time.Now()
	caKey, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	ca, err := Sign(&x509.Certificate{
		Subject:               pkix.Name{CommonName: "ca"},
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		IsCA:                  true,
		BasicConstraintsValid: true,
		KeyUsage:              x509.KeyUsageCertSign,
	}, nil, caKey.Public(), caKey)
	if err != nil {
		t.Fatal(err)
	}
	if err := ca.CheckSignatureFrom(ca); err != nil {
		t.Errorf("CA is not self-signed: %v", err)
	}

	leafKey, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	leaf, err := Sign(&x509.Certificate{
		Subject:     pkix.Name{CommonName: "leaf"},
		DNSNames:    []string{"leaf.example"},
		NotBefore:   now.Add(-time.Minute),
		NotAfter:    now.Add(time.Hour),
		KeyUsage:    x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}, ca, leafKey.Public(), caKey)
	if err != nil {
		t.Fatal(err)
	}
	pool := x509.NewCertPool()
	pool.AddCert(ca)
	if _, err := leaf.Verify(x509.VerifyOptions{Roots: pool, DNSName: "leaf.example"}); err != nil {
		t.Errorf("leaf does not verify against the CA: %v", err)
	}
	if leaf.SerialNumber.Sign() <= 0 || leaf.SerialNumber.Cmp(ca.SerialNumber) == 0 {
		t.Errorf("serial numbers: CA %v, leaf %v; want positive and distinct", ca.SerialNumber, leaf.SerialNumber)
	}
}

func TestPEMRoundTrip(t *testing.T) {
	key, err := NewKey()
	if err != nil {
		t.Fatal(err)
	}
	cert, err := Sign(&x509.Certificate{Subject: pkix.Name{CommonName: "x"}, NotAfter: time.Now().Add(time.Hour)}, nil, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}

	cb, _ := pem.Decode(CertPEM(cert.Raw))
	if cb == nil || cb.Type != "CERTIFICATE" {
		t.Fatalf("CertPEM block = %v, want a CERTIFICATE", cb)
	}
	keyPEM, err := KeyPEM(key)
	if err != nil {
		t.Fatal(err)
	}
	kb, _ := pem.Decode(keyPEM)
	if kb == nil || kb.Type != "EC PRIVATE KEY" {
		t.Fatalf("KeyPEM block = %v, want an EC PRIVATE KEY", kb)
	}
	parsed, err := x509.ParseECPrivateKey(kb.Bytes)
	if err != nil {
		t.Fatal(err)
	}
	if !parsed.Equal(key) {
		t.Error("KeyPEM does not round-trip the key")
	}
}
