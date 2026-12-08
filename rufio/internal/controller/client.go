package controller

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dario.cat/mergo"
	"github.com/bmc-toolbox/bmclib/v2"
	"github.com/bmc-toolbox/bmclib/v2/providers/homeassistant"
	"github.com/bmc-toolbox/bmclib/v2/providers/intelamt"
	"github.com/bmc-toolbox/bmclib/v2/providers/rpc"
	"github.com/ccoveille/go-safecast/v2"
	"github.com/go-logr/logr"
	bmc "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell/bmc"
)

// ClientFunc defines a func that returns a bmclib.Client.
type ClientFunc func(ctx context.Context, log logr.Logger, hostIP, username, password string, opts *BMCOptions) (*bmclib.Client, error)

// NewClientFunc returns a new BMCClientFactoryFunc. The timeout parameter determines the
// maximum time to probe for compatible interfaces; tls whether BMC certificates are verified.
func NewClientFunc(timeout time.Duration, tls TLSVerification) ClientFunc {
	warner := &tlsWarner{}

	// Initializes a bmclib client based on input host and credentials
	// Establishes a connection with the bmc with client.Open
	// Returns a bmclib.Client.
	return func(ctx context.Context, log logr.Logger, hostIP, username, password string, opts *BMCOptions) (*bmclib.Client, error) {
		var o []bmclib.Option
		if opts != nil {
			o = append(o, opts.Translate(hostIP)...)
		}
		log = log.WithValues("host", hostIP, "username", username)
		o = append(o, bmclib.WithLogger(log))
		switch {
		case tls.verify(opts):
			o = append(o, bmclib.WithSecureTLS(tls.RootCAs))
		case opts == nil || !opts.insecureTLS:
			warner.warn(log, hostIP)
		}
		client := bmclib.NewClient(hostIP, username, password, o...)

		ctx, cancel := context.WithTimeout(ctx, timeout)
		defer cancel()

		var named []string
		if opts != nil && opts.ProviderOptions != nil {
			named = toStringSlice(opts.PreferredOrder)
		}
		if tls.verify(opts) {
			client.Registry.Drivers = verifiedDrivers(client.Registry.Drivers, named, opts.amtPinned())
		}
		pinAMT(client, log, hostIP, username, password, opts)
		if len(named) > 0 {
			client.Registry.Drivers = client.Registry.PreferDriver(named...)
		}
		if err := client.Open(ctx); err != nil {
			md := client.GetMetadata()
			log.Info("Failed to open connection to BMC", "error", err, "providersAttempted", md.ProvidersAttempted, "successfulProvider", md.SuccessfulOpenConns)

			return nil, fmt.Errorf("failed to open connection to BMC: %w", err)
		}
		md := client.GetMetadata()
		log.Info("Connected to BMC", "providersAttempted", md.ProvidersAttempted, "successfulProvider", md.SuccessfulOpenConns)

		return client, nil
	}
}

// amtPin returns the AMT certificate fingerprint the connection pins, normalized to what the
// AMT library compares: lower-case hex without colons. It is empty when there is none.
func (b *BMCOptions) amtPin() string {
	if b == nil || b.ProviderOptions == nil || b.IntelAMT == nil {
		return ""
	}

	return strings.ToLower(strings.ReplaceAll(b.IntelAMT.PinnedCertSHA256, ":", ""))
}

// amtPinned reports whether the connection authenticates its AMT device with a pinned
// certificate. The pin is only checked on a TLS connection, and the AMT scheme defaults to
// http, so a pin with any other scheme than https authenticates nothing.
func (b *BMCOptions) amtPinned() bool {
	return b.amtPin() != "" && b.IntelAMT.HostScheme == "https"
}

// pinAMT pins the AMT certificate of a connection that asks for it. bmclib has no client option
// for the pin, so the AMT driver it registered is replaced, in the same place in the order, by
// one that has it.
func pinAMT(client *bmclib.Client, log logr.Logger, host, username, password string, opts *BMCOptions) {
	pin := opts.amtPin()
	if pin == "" {
		return
	}

	port, err := safecast.Convert[uint32](opts.IntelAMT.Port)
	if err != nil || port == 0 {
		port = 16992
	}
	scheme := opts.IntelAMT.HostScheme
	if scheme == "" {
		scheme = "http"
	}

	amt := intelamt.New(host, username, password,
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

type BMCOptions struct {
	*bmc.ProviderOptions
	rpcSecrets map[rpc.Algorithm][]string
	// insecureTLS is the connection's insecureTLS: its certificate is never verified.
	insecureTLS bool
}

func (b BMCOptions) Translate(host string) []bmclib.Option {
	o := []bmclib.Option{}

	if b.ProviderOptions == nil {
		return o
	}

	// redfish options
	if b.Redfish != nil {
		if b.Redfish.Port != 0 {
			o = append(o, bmclib.WithRedfishPort(strconv.Itoa(b.Redfish.Port)))
		}
		if b.Redfish.UseBasicAuth {
			o = append(o, bmclib.WithRedfishUseBasicAuth(true))
		}
		if b.Redfish.SystemName != "" {
			o = append(o, bmclib.WithRedfishSystemName(b.Redfish.SystemName))
		}
		if b.Redfish.DisableEtagMatch {
			o = append(o, bmclib.WithRedfishEtagMatchDisabled(true))
		}
	}

	// ipmi options
	if b.IPMI != nil {
		if b.IPMI.Port != 0 {
			o = append(o, bmclib.WithIpmitoolPort(strconv.Itoa(b.IPMI.Port)))
		}
		if b.IPMI.CipherSuite != "" {
			o = append(o, bmclib.WithIpmitoolCipherSuite(b.IPMI.CipherSuite))
		}
	}

	// intelAmt options
	if b.IntelAMT != nil {
		// must not be negative, must not be greater than the uint32 max value
		p, err := safecast.Convert[uint32](b.IntelAMT.Port)
		if err != nil {
			p = 16992
		}
		amtPort := bmclib.WithIntelAMTPort(p)
		amtScheme := bmclib.WithIntelAMTHostScheme(b.IntelAMT.HostScheme)
		o = append(o, amtPort, amtScheme)
	}

	// rpc options
	if b.RPC != nil {
		op := b.translateRPC(host)
		o = append(o, bmclib.WithRPCOpt(op))
	}

	// homeassistant options
	if b.HomeAssistant != nil {
		haConfig := b.translateHomeAssistant()
		o = append(o, bmclib.WithHomeAssistantOpt(haConfig))
	}

	return o
}

func (b BMCOptions) translateRPC(host string) rpc.Provider {
	s := map[rpc.Algorithm][]string{}
	if b.rpcSecrets != nil {
		s = b.rpcSecrets
	}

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
		ConsumerURL: b.RPC.ConsumerURL,
		Host:        host,
		Opts:        toRPCOpts(b.RPC),
	}
	if len(s) > 0 {
		o.Opts.HMAC.Secrets = s
	}

	_ = mergo.Merge(&o, &defaults, mergo.WithOverride, mergo.WithTransformers(&rpc.Provider{}))

	return o
}

func (b BMCOptions) translateHomeAssistant() homeassistant.Config {
	o := homeassistant.Config{
		SwitchEntityID:             b.HomeAssistant.SwitchEntityID,
		PowerOperationDelaySeconds: b.HomeAssistant.PowerOperationDelaySeconds,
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
	if s.AppendAlgoToHeaderDisabled {
		opt.AppendAlgoToHeaderDisabled = s.AppendAlgoToHeaderDisabled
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
	if h.PrefixSigDisabled {
		opt.PrefixSigDisabled = h.PrefixSigDisabled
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

// convert a slice of ProviderName to a slice of string.
func toStringSlice(p []bmc.ProviderName) []string {
	var s []string
	for _, v := range p {
		s = append(s, v.String())
	}
	return s
}
