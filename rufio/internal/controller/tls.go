package controller

import (
	"crypto/x509"
	"errors"
	"fmt"
	"os"
	"strings"
	"sync"

	"github.com/go-logr/logr"
	"github.com/jacobweinstock/registrar"
)

// TLSVerification is whether Rufio verifies the TLS certificates BMCs present. bmclib skips
// verification unless asked, so without it Rufio talks to any BMC that answers on the address.
type TLSVerification struct {
	// Enabled verifies the certificate of every BMC whose connection does not set insecureTLS.
	Enabled bool
	// RootCAs are the certificate authorities BMC certificates must chain to; nil means the
	// system pool.
	RootCAs *x509.CertPool
}

// verify reports whether the connection opts belongs to is verified.
func (t TLSVerification) verify(opts *BMCOptions) bool {
	return t.Enabled && (opts == nil || !opts.insecureTLS)
}

// unverifiedProtocols are the bmclib protocols TLS verification does not cover: IPMI has no TLS,
// and the Intel AMT library accepts self-signed certificates whatever bmclib is told, unless the
// certificate is pinned (intelAMT.pinnedCertSHA256).
var unverifiedProtocols = map[string]bool{"ipmi": true, "AMT": true}

// verifiedDrivers keeps, of drivers, those whose certificates verification covers, and those the
// connection names in its preferredOrder: naming a provider is choosing it. amtPinned says the
// connection pins the AMT certificate and reaches it over https, which authenticates the device,
// so AMT is kept too (a pin over plain http authenticates nothing). Without this, a BMC
// whose certificate fails verification would silently be reached over IPMI or AMT instead.
// "ipmi" and "ipmitool" both name the two IPMI drivers, as Tinkerbell calls bmclib's ipmitool "ipmi".
func verifiedDrivers(drivers registrar.Drivers, named []string, amtPinned bool) registrar.Drivers {
	chosen := map[string]bool{}
	for _, n := range named {
		chosen[strings.ToLower(n)] = true
	}

	kept := registrar.Drivers{}

	for _, d := range drivers {
		switch {
		case !unverifiedProtocols[d.Protocol], chosen[strings.ToLower(d.Name)], amtPinned && d.Protocol == "AMT":
		case d.Protocol == "ipmi" && (chosen["ipmi"] || chosen["ipmitool"]):
		default:
			continue
		}

		kept = append(kept, d)
	}

	return kept
}

// LoadBMCRootCAs returns the system certificate pool with the PEM certificates in file added.
// An empty file name returns the system pool alone.
func LoadBMCRootCAs(file string) (*x509.CertPool, error) {
	pool, err := x509.SystemCertPool()
	if err != nil || pool == nil {
		pool = x509.NewCertPool()
	}

	if file == "" {
		return pool, nil
	}

	data, err := os.ReadFile(file)
	if err != nil {
		return nil, fmt.Errorf("reading the BMC CA file: %w", err)
	}

	if !pool.AppendCertsFromPEM(data) {
		return nil, errors.New("the BMC CA file holds no PEM certificate")
	}

	return pool, nil
}

// tlsWarner says, once per BMC host and process, that a BMC's certificate is not verified
// although its connection does not set insecureTLS.
type tlsWarner struct {
	seen sync.Map
}

func (w *tlsWarner) warn(log logr.Logger, host string) {
	if _, seen := w.seen.LoadOrStore(host, struct{}{}); seen {
		return
	}

	log.Info("if this BMC is reached over TLS, its certificate is not verified although its connection does not set insecureTLS; "+
		"start Rufio with --rufio-verify-bmc-tls to verify it, or set insecureTLS: true to say this is intended", "host", host)
}
