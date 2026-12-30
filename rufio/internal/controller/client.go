package controller

import (
	"context"
	"crypto/x509"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dario.cat/mergo"
	"github.com/bmc-toolbox/bmclib/v2"
	"github.com/bmc-toolbox/bmclib/v2/providers/asrockrack"
	"github.com/bmc-toolbox/bmclib/v2/providers/compal"
	"github.com/bmc-toolbox/bmclib/v2/providers/dell"
	"github.com/bmc-toolbox/bmclib/v2/providers/homeassistant"
	"github.com/bmc-toolbox/bmclib/v2/providers/intelamt"
	"github.com/bmc-toolbox/bmclib/v2/providers/ipmi"
	"github.com/bmc-toolbox/bmclib/v2/providers/ipmitool"
	"github.com/bmc-toolbox/bmclib/v2/providers/lenovo"
	"github.com/bmc-toolbox/bmclib/v2/providers/openbmc"
	"github.com/bmc-toolbox/bmclib/v2/providers/redfish"
	"github.com/bmc-toolbox/bmclib/v2/providers/rpc"
	"github.com/bmc-toolbox/bmclib/v2/providers/supermicro"
	"github.com/ccoveille/go-safecast/v2"
	"github.com/go-logr/logr"
	bmc "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
)

// Credentials is what opening a session to a BMC needs from the cluster, read by the controller
// that opens it: the connection's Secrets and ConfigMap.
type Credentials struct {
	// Username and Password are from the Secret credentialsSecretRef names. The RPC provider needs
	// neither.
	Username, Password string
	// RPCSecrets are the RPC provider's HMAC secrets, by algorithm.
	RPCSecrets map[rpc.Algorithm][]string
	// CABundle is the PEM certificates of the ConfigMap tls.caBundleConfigMapRef names.
	CABundle []byte
}

// ClientFunc defines a func that returns a bmclib.Client for conn, opened with creds.
type ClientFunc func(ctx context.Context, log logr.Logger, conn *bmc.Connection, creds Credentials) (*bmclib.Client, error)

// clientOptions are how a ClientFunc opens sessions, whatever the connection.
type clientOptions struct {
	log logr.Logger
	// timeout is the maximum time to probe for compatible interfaces.
	timeout time.Duration
	// tls is the process-wide TLS verification setting a connection without tls follows.
	tls TLSVerification
	// warn says once per host that an unverified BMC's connection did not choose it.
	warn *tlsWarner
}

// NewClientFunc returns a new ClientFunc. The timeout parameter determines the maximum time to
// probe for compatible interfaces; tls whether the certificates of BMCs whose connection does not
// say are verified.
func NewClientFunc(timeout time.Duration, tls TLSVerification) ClientFunc {
	warner := &tlsWarner{}

	return func(ctx context.Context, log logr.Logger, conn *bmc.Connection, creds Credentials) (*bmclib.Client, error) {
		return newBMCClient(ctx, conn, creds, clientOptions{log: log, timeout: timeout, tls: tls, warn: warner})
	}
}

// newBMCClient initializes a bmclib client for conn, as buildBMCClient does, and establishes a
// connection with the BMC with client.Open. It returns the client.
func newBMCClient(ctx context.Context, conn *bmc.Connection, creds Credentials, opts clientOptions) (*bmclib.Client, error) {
	client := buildBMCClient(conn, creds, opts)
	log := opts.log.WithValues("host", conn.Host, "username", creds.Username)

	ctx, cancel := context.WithTimeout(ctx, opts.timeout)
	defer cancel()

	if err := client.Open(ctx); err != nil {
		md := client.GetMetadata()
		log.Info("Failed to open connection to BMC", "error", err, "providersAttempted", md.ProvidersAttempted, "successfulProvider", md.SuccessfulOpenConns)

		return nil, fmt.Errorf("failed to open connection to BMC: %w", err)
	}
	md := client.GetMetadata()
	log.Info("Connected to BMC", "providersAttempted", md.ProvidersAttempted, "successfulProvider", md.SuccessfulOpenConns)

	return client, nil
}

// buildBMCClient returns the bmclib client for conn, not opened. providerSelection decides the
// providers it registers (Only) and the order it tries them in (Prefer, and Only's listed order),
// and tls whether and against what it verifies the BMC's certificate. extra are applied last.
func buildBMCClient(conn *bmc.Connection, creds Credentials, opts clientOptions, extra ...bmclib.Option) *bmclib.Client {
	log := opts.log.WithValues("host", conn.Host, "username", creds.Username)
	o := Translate(conn, creds)
	o = append(o, bmclib.WithLogger(log))

	verify := verifies(conn, opts.tls)
	switch {
	case verify:
		o = append(o, bmclib.WithSecureTLS(rootCAs(opts.tls, creds)))
	case !verificationDisabled(conn) && opts.warn != nil:
		opts.warn.warn(log, conn.Host)
	}
	o = append(o, extra...)
	client := bmclib.NewClient(conn.Host, creds.Username, creds.Password, o...)

	named := selectedProviders(conn)
	if verify {
		client.Registry.Drivers = verifiedDrivers(client.Registry.Drivers, named, amtPinned(conn))
	}
	pinAMT(client, log, conn.Host, creds, conn.ProviderOptions)
	if len(named) > 0 {
		client.Registry.Drivers = client.Registry.PreferDriver(named...)
	}

	return client
}

// verificationDisabled reports whether conn says its BMC's certificate is never verified.
func verificationDisabled(conn *bmc.Connection) bool {
	return conn.TLS != nil && conn.TLS.VerificationDisabled != nil && *conn.TLS.VerificationDisabled
}

// verifies reports whether the BMC certificate of conn is verified (decision D1). tls.verificationDisabled
// decides when set: true never verifies and false always does, whatever the flag says. A connection
// that names a CA bundle and does not say otherwise is verified: the bundle has no other use. Else
// the process-wide flag decides.
func verifies(conn *bmc.Connection, flag TLSVerification) bool {
	if t := conn.TLS; t != nil {
		if t.VerificationDisabled != nil {
			return !*t.VerificationDisabled
		}
		if t.CABundleConfigMapRef != nil {
			return true
		}
	}

	return flag.Enabled
}

// rootCAs is the pool a verified BMC's certificate must chain to: the process-wide authorities
// (the system pool, and the --rufio-bmc-ca-file ones) with the certificates of the connection's CA
// bundle added. It is nil, the system pool, when the connection has no bundle and the process no
// authorities of its own.
func rootCAs(flag TLSVerification, creds Credentials) *x509.CertPool {
	if len(creds.CABundle) == 0 {
		return flag.RootCAs
	}

	var pool *x509.CertPool
	switch {
	case flag.RootCAs != nil:
		pool = flag.RootCAs.Clone()
	default:
		var err error
		if pool, err = x509.SystemCertPool(); err != nil || pool == nil {
			pool = x509.NewCertPool()
		}
	}
	pool.AppendCertsFromPEM(creds.CABundle)

	return pool
}

// bmclibNames are the names bmclib registers its providers under, by the name v1alpha2 gives them.
var bmclibNames = map[bmc.ProviderName]string{
	bmc.ProviderNameASRockRack:    asrockrack.ProviderName,
	bmc.ProviderNameCompal:        compal.ProviderName,
	bmc.ProviderNameDell:          dell.ProviderName,
	bmc.ProviderNameHomeAssistant: homeassistant.ProviderName,
	bmc.ProviderNameIntelAMT:      intelamt.ProviderName,
	bmc.ProviderNameIPMI:          ipmi.ProviderName,
	bmc.ProviderNameIPMITool:      ipmitool.ProviderName,
	bmc.ProviderNameLenovo:        lenovo.ProviderName,
	bmc.ProviderNameOpenBMC:       openbmc.ProviderName,
	bmc.ProviderNameRedfish:       redfish.ProviderName,
	bmc.ProviderNameRPC:           rpc.ProviderName,
	bmc.ProviderNameSupermicro:    supermicro.ProviderName,
}

// selectedProviders returns the bmclib names of the providers conn's providerSelection lists, in
// order, whatever its policy.
func selectedProviders(conn *bmc.Connection) []string {
	if conn.ProviderSelection == nil {
		return nil
	}
	var names []string
	for _, p := range conn.ProviderSelection.Providers {
		if n, ok := bmclibNames[p]; ok {
			names = append(names, n)
		}
	}

	return names
}

// amtPin returns the AMT certificate fingerprint the connection pins, normalized to what the
// AMT library compares: lower-case hex without colons. It is empty when there is none.
func amtPin(po *bmc.ProviderOptions) string {
	if po == nil || po.IntelAMT == nil {
		return ""
	}

	return strings.ToLower(strings.ReplaceAll(po.IntelAMT.PinnedCertSHA256, ":", ""))
}

// amtPinned reports whether the connection authenticates its AMT device with a pinned
// certificate. The pin is only checked on a TLS connection, and the AMT scheme defaults to
// http, so a pin with any other scheme than https authenticates nothing.
func amtPinned(conn *bmc.Connection) bool {
	return amtPin(conn.ProviderOptions) != "" && conn.ProviderOptions.IntelAMT.HostScheme == "https"
}

// pinAMT pins the AMT certificate of a connection that asks for it. bmclib has no client option
// for the pin, so the AMT driver it registered is replaced, in the same place in the order, by
// one that has it. The pin applies whatever tls says: tls.verificationDisabled does not turn it off.
func pinAMT(client *bmclib.Client, log logr.Logger, host string, creds Credentials, po *bmc.ProviderOptions) {
	pin := amtPin(po)
	if pin == "" {
		return
	}

	port, err := safecast.Convert[uint32](po.IntelAMT.Port)
	if err != nil || port == 0 {
		port = 16992
	}
	scheme := po.IntelAMT.HostScheme
	if scheme == "" {
		scheme = "http"
	}

	amt := intelamt.New(host, creds.Username, creds.Password,
		intelamt.WithLogger(log),
		intelamt.WithPort(port),
		intelamt.WithHostScheme(scheme),
		intelamt.WithPinnedCert(pin),
	)
	for i, d := range client.Registry.Drivers {
		if d.Protocol == intelamt.ProviderProtocol {
			client.Registry.Drivers[i].DriverInterface = amt
		}
	}
}

// Translate returns the bmclib options that configure the providers of conn: their ports and
// settings, and, for policy Only, the providers bmclib registers.
func Translate(conn *bmc.Connection, creds Credentials) []bmclib.Option {
	o := []bmclib.Option{}

	if conn.ProviderSelection != nil && conn.ProviderSelection.Policy == bmc.ProviderSelectionPolicyOnly {
		// The rpc and homeassistant providers are registered when configured, and then alone; they
		// are not among the names WithProviders limits.
		var names []string
		for _, n := range selectedProviders(conn) {
			if n != rpc.ProviderName && n != homeassistant.ProviderName {
				names = append(names, n)
			}
		}
		if len(names) > 0 {
			o = append(o, bmclib.WithProviders(names...))
		}
	}

	po := conn.ProviderOptions
	if po == nil {
		return o
	}

	// redfish options
	if r := po.Redfish; r != nil {
		if r.Port != 0 {
			o = append(o, bmclib.WithRedfishPort(strconv.Itoa(int(r.Port))))
		}
		if r.UseBasicAuth != nil && *r.UseBasicAuth {
			o = append(o, bmclib.WithRedfishUseBasicAuth(true))
		}
		if r.SystemName != "" {
			o = append(o, bmclib.WithRedfishSystemName(r.SystemName))
		}
		if r.EtagMatchDisabled != nil && *r.EtagMatchDisabled {
			o = append(o, bmclib.WithRedfishEtagMatchDisabled(true))
		}
	}

	// ipmitool options
	if i := po.IPMITool; i != nil {
		if i.Port != 0 {
			o = append(o, bmclib.WithIpmitoolPort(strconv.Itoa(int(i.Port))))
		}
		if i.CipherSuite != "" {
			o = append(o, bmclib.WithIpmitoolCipherSuite(i.CipherSuite))
		}
	}

	// intelAmt options
	if a := po.IntelAMT; a != nil {
		// must not be negative, must not be greater than the uint32 max value
		p, err := safecast.Convert[uint32](a.Port)
		if err != nil {
			p = 16992
		}
		o = append(o, bmclib.WithIntelAMTPort(p), bmclib.WithIntelAMTHostScheme(a.HostScheme))
	}

	// rpc options
	if po.RPC != nil {
		o = append(o, bmclib.WithRPCOpt(translateRPC(po.RPC, conn.Host, creds.RPCSecrets)))
	}

	// homeassistant options
	if po.HomeAssistant != nil {
		o = append(o, bmclib.WithHomeAssistantOpt(translateHomeAssistant(po.HomeAssistant)))
	}

	return o
}

func translateRPC(r *bmc.RPCOptions, host string, s map[rpc.Algorithm][]string) rpc.Provider {
	defaults := rpc.Provider{
		Opts: rpc.Opts{
			Request: rpc.RequestOpts{
				TimestampHeader: "X-Rufio-Timestamp",
			},
			Signature: rpc.SignatureOpts{
				HeaderName:             "X-Rufio-Signature",
				IncludedPayloadHeaders: []string{"X-Rufio-Timestamp"},
			},
		},
	}
	o := rpc.Provider{
		ConsumerURL: r.ConsumerURL,
		Host:        host,
		Opts:        toRPCOpts(r),
	}
	if len(s) > 0 {
		o.Opts.HMAC.Secrets = s
	}

	_ = mergo.Merge(&o, &defaults, mergo.WithOverride, mergo.WithTransformers(&rpc.Provider{}))

	return o
}

func translateHomeAssistant(h *bmc.HomeAssistantOptions) homeassistant.Config {
	delay, err := safecast.Convert[uint32](h.PowerOperationDelaySeconds)
	if err != nil {
		delay = 0
	}
	o := homeassistant.Config{
		SwitchEntityID:             h.SwitchEntityID,
		PowerOperationDelaySeconds: delay,
	}

	return o
}

func toRPCOpts(r *bmc.RPCOptions) rpc.Opts {
	opt := rpc.Opts{}

	if r == nil {
		return opt
	}
	opt.Request = toRequestOpts(r.Request)
	opt.Signature = toSignatureOpts(r.Signature)
	opt.HMAC = toHMACOpts(r.HMAC)
	opt.Experimental = toExperimentalOpts(r.Experimental)

	return opt
}

func toRequestOpts(r *bmc.RequestOpts) rpc.RequestOpts {
	opt := rpc.RequestOpts{}
	if r == nil {
		return opt
	}
	if r.HTTPContentType != "" {
		opt.HTTPContentType = r.HTTPContentType
	}
	if r.HTTPMethod != "" {
		opt.HTTPMethod = r.HTTPMethod
	}
	if len(r.StaticHeaders) > 0 {
		opt.StaticHeaders = r.StaticHeaders
	}
	if r.TimestampFormat != "" {
		opt.TimestampFormat = r.TimestampFormat
	}
	if r.TimestampHeader != "" {
		opt.TimestampHeader = r.TimestampHeader
	}

	return opt
}

func toSignatureOpts(s *bmc.SignatureOpts) rpc.SignatureOpts {
	opt := rpc.SignatureOpts{}

	if s == nil {
		return opt
	}
	if s.HeaderName != "" {
		opt.HeaderName = s.HeaderName
	}
	if s.AppendAlgorithmToHeaderDisabled != nil && *s.AppendAlgorithmToHeaderDisabled {
		opt.AppendAlgoToHeaderDisabled = true
	}
	if len(s.IncludedPayloadHeaders) > 0 {
		opt.IncludedPayloadHeaders = s.IncludedPayloadHeaders
	}

	return opt
}

func toHMACOpts(h *bmc.HMACOpts) rpc.HMACOpts {
	opt := rpc.HMACOpts{}

	if h == nil {
		return opt
	}
	if h.AlgorithmPrefixDisabled != nil && *h.AlgorithmPrefixDisabled {
		opt.PrefixSigDisabled = true
	}

	return opt
}

func toExperimentalOpts(e *bmc.ExperimentalOpts) rpc.Experimental {
	opt := rpc.Experimental{}

	if e == nil {
		return opt
	}
	if e.CustomRequestPayload != "" {
		opt.CustomRequestPayload = []byte(e.CustomRequestPayload)
	}
	if e.DotPath != "" {
		opt.DotPath = e.DotPath
	}

	return opt
}
