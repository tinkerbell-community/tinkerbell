package controller

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"

	"github.com/go-logr/logr"
	"github.com/go-logr/logr/funcr"
	"github.com/jacobweinstock/registrar"
)

func TestTLSVerificationAppliesToConnectionsThatAskForIt(t *testing.T) {
	disabled, enabled := true, false
	for name, tc := range map[string]struct {
		tls  TLSVerification
		conn *bmc.TLS
		want bool
	}{
		"flag off, tls unset":                          {tls: TLSVerification{}, want: false},
		"flag on, tls unset":                           {tls: TLSVerification{Enabled: true}, want: true},
		"flag on, verification disabled":               {tls: TLSVerification{Enabled: true}, conn: &bmc.TLS{VerificationDisabled: &disabled}, want: false},
		"flag off, verification forced":                {tls: TLSVerification{}, conn: &bmc.TLS{VerificationDisabled: &enabled}, want: true},
		"flag off, a CA bundle and nothing else":       {tls: TLSVerification{}, conn: &bmc.TLS{CABundleConfigMapRef: &bmc.ConfigMapKeyReference{Name: "ca", Key: "ca.crt"}}, want: true},
		"flag on, empty tls follows the flag":          {tls: TLSVerification{Enabled: true}, conn: &bmc.TLS{}, want: true},
		"flag off, empty tls follows the flag":         {tls: TLSVerification{}, conn: &bmc.TLS{}, want: false},
		"flag on, a CA bundle and verification forced": {tls: TLSVerification{Enabled: true}, conn: &bmc.TLS{VerificationDisabled: &enabled, CABundleConfigMapRef: &bmc.ConfigMapKeyReference{Name: "ca", Key: "ca.crt"}}, want: true},
	} {
		got := verifies(&bmc.Connection{Host: "10.0.0.1", TLS: tc.conn}, tc.tls)
		if got != tc.want {
			t.Errorf("%s: verifies = %v, want %v", name, got, tc.want)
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

	if got := names(verifiedDrivers(drivers, nil, false)); !slices.Equal(got, []string{"gofish", "supermicro"}) {
		t.Errorf("without a preferred order got %v, want only the TLS providers", got)
	}

	// Naming a provider in preferredOrder is choosing it, TLS or not.
	if got := names(verifiedDrivers(drivers, []string{"ipmi", "IntelAMT"}, false)); !slices.Equal(got, []string{"gofish", "supermicro", "ipmitool", "ipmi", "IntelAMT"}) {
		t.Errorf("with IPMI and AMT named got %v, want them kept", got)
	}
}

// A pinned certificate authenticates an AMT device, so AMT needs no preferredOrder to be tried
// with TLS verification on.
func TestVerifiedDriversKeepAMTWhenItsCertificateIsPinned(t *testing.T) {
	drivers := registrar.Drivers{
		{Name: "gofish", Protocol: "redfish"},
		{Name: "ipmitool", Protocol: "ipmi"},
		{Name: "IntelAMT", Protocol: "AMT"},
	}
	var got []string
	for _, d := range verifiedDrivers(drivers, nil, true) {
		got = append(got, d.Name)
	}
	if want := []string{"gofish", "IntelAMT"}; !slices.Equal(got, want) {
		t.Errorf("got %v, want %v: only AMT is vouched for by the pin, IPMI still is not", got, want)
	}
}

func amtConnection(host string, port int, pin string) *bmc.Connection {
	return &bmc.Connection{Host: host, ProviderOptions: &bmc.ProviderOptions{IntelAMT: &bmc.IntelAMTOptions{Port: int32(port), HostScheme: "https", PinnedCertSHA256: pin}}}
}

// With verification on, the AMT provider is used for a device whose certificate matches the pin,
// and refuses one that does not: the pin reaches bmclib's AMT provider.
func TestAMTCertificatePinReachesTheProvider(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusNotFound)
	}))
	defer srv.Close()

	host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
	port, _ := strconv.Atoi(portStr)
	sum := sha256.Sum256(srv.Certificate().Raw)
	right := hex.EncodeToString(sum[:])
	wrong := strings.Repeat("00", sha256.Size)

	open := func(pin string) string {
		_, err := NewClientFunc(10*time.Second, TLSVerification{Enabled: true})(context.Background(), logr.Discard(), amtConnection(host, port, pin), Credentials{Username: "admin", Password: "pw"})
		if err == nil {
			t.Fatal("opening a plain test server as a BMC must fail")
		}
		return err.Error()
	}

	if got := open(wrong); !strings.Contains(got, "pinned fingerprint") {
		t.Errorf("wrong pin: error %q does not say the certificate does not match the pin", got)
	}
	if got := open(right); strings.Contains(got, "pinned fingerprint") {
		t.Errorf("right pin: error %q blames the pin", got)
	}
}

// A pin is only checked on a TLS connection: with the default scheme (http) the AMT driver
// would send its commands in clear text to an unauthenticated device, so it is dropped under
// verification exactly as for an unpinned connection.
func TestAMTPinOverPlainHTTPIsNotUsed(t *testing.T) {
	for name, scheme := range map[string]string{"http": "http", "unset": ""} {
		t.Run(name, func(t *testing.T) {
			var wsman atomic.Int32
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if strings.Contains(r.URL.Path, "wsman") {
					wsman.Add(1)
				}
				w.WriteHeader(http.StatusNotFound)
			}))
			defer srv.Close()

			host, portStr, _ := net.SplitHostPort(srv.Listener.Addr().String())
			port, _ := strconv.Atoi(portStr)
			conn := amtConnection(host, port, strings.Repeat("00", sha256.Size))
			conn.ProviderOptions.IntelAMT.HostScheme = scheme

			if _, err := NewClientFunc(10*time.Second, TLSVerification{Enabled: true})(context.Background(), logr.Discard(), conn, Credentials{Username: "admin", Password: "pw"}); err == nil {
				t.Fatal("opening a plain test server as a BMC must fail")
			}
			if n := wsman.Load(); n != 0 {
				t.Errorf("%d AMT requests were sent over plain HTTP, want none", n)
			}
		})
	}
}
