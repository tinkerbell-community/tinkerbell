package smee

import (
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path"
	"reflect"
	"strings"
	"time"

	"dario.cat/mergo"
	"github.com/go-logr/logr"
	"github.com/google/uuid"
	"github.com/insomniacslk/dhcp/dhcpv4"
	"github.com/insomniacslk/dhcp/dhcpv4/server4"
	"github.com/insomniacslk/dhcp/dhcpv6"
	"github.com/insomniacslk/dhcp/iana"
	"github.com/prometheus/client_golang/prometheus"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/constant"
	"github.com/tinkerbell/tinkerbell/pkg/data"
	"github.com/tinkerbell/tinkerbell/pkg/listener"
	tftphandler "github.com/tinkerbell/tinkerbell/pkg/tftp/handler"
	tftpserver "github.com/tinkerbell/tinkerbell/pkg/tftp/server"
	"github.com/tinkerbell/tinkerbell/smee/internal/bootstrap"
	"github.com/tinkerbell/tinkerbell/smee/internal/dhcp"
	v6 "github.com/tinkerbell/tinkerbell/smee/internal/dhcp/dhcpv6"
	reservationv6 "github.com/tinkerbell/tinkerbell/smee/internal/dhcp/dhcpv6/handler/reservation"
	statelessv6 "github.com/tinkerbell/tinkerbell/smee/internal/dhcp/dhcpv6/handler/stateless"
	serverv6 "github.com/tinkerbell/tinkerbell/smee/internal/dhcp/dhcpv6/server"
	"github.com/tinkerbell/tinkerbell/smee/internal/dhcp/handler/proxy"
	"github.com/tinkerbell/tinkerbell/smee/internal/dhcp/handler/reservation"
	"github.com/tinkerbell/tinkerbell/smee/internal/dhcp/server"
	"github.com/tinkerbell/tinkerbell/smee/internal/hardware"
	"github.com/tinkerbell/tinkerbell/smee/internal/ipxe/binary"
	"github.com/tinkerbell/tinkerbell/smee/internal/ipxe/script"
	"github.com/tinkerbell/tinkerbell/smee/internal/iso"
	"github.com/tinkerbell/tinkerbell/smee/internal/metric"
	"github.com/tinkerbell/tinkerbell/smee/internal/osie"
	"github.com/tinkerbell/tinkerbell/smee/internal/syslog"
	"golang.org/x/sync/errgroup"
	k8suuid "k8s.io/apimachinery/pkg/util/uuid"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/leaderelection"
	"k8s.io/client-go/tools/leaderelection/resourcelock"
)

const (
	// dhcpLeaderElectionID is the name of the Lease used to elect the single
	// Smee instance that serves DHCP.
	dhcpLeaderElectionID = "smee-dhcp.tinkerbell.org"

	// DHCP leader election timings. These match client-go's defaults, but are
	// stated explicitly because DHCP correctness depends on the relationship
	// between them: a challenger waits dhcpLeaseDuration past the last renewal
	// it observed before taking over, while this instance stops serving at
	// dhcpRenewDeadline, so the two never answer at the same time.
	dhcpLeaseDuration = 15 * time.Second
	dhcpRenewDeadline = 10 * time.Second
	dhcpRetryPeriod   = 2 * time.Second

	// serviceAccountNamespaceFile is where a pod's own namespace is projected.
	// Used when no leader election namespace is configured.
	serviceAccountNamespaceFile = "/var/run/secrets/kubernetes.io/serviceaccount/namespace"
)

// MetricsRegistry returns the Prometheus registry that contains all Smee metrics.
// It can be used to serve Smee metrics on a dedicated endpoint (e.g. /smee/metrics).
func MetricsRegistry() *prometheus.Registry {
	return metric.Registry
}

// BackendReader is the interface for getting data from a backend.
type BackendReader interface {
	FilterHardware(ctx context.Context, opts data.HardwareFilter) (*v1alpha2.Hardware, error)
}

type dhcpv6BootURLSource interface {
	InfoOptions() []v6.InfoOption
	BootURL(info v6.Info, netboot *dhcp.Netboot, traceparent string) (string, error)
}

const schemeHTTP = "http"

const (
	DHCPModeProxy           DHCPMode   = "proxy"
	DHCPModeReservation     DHCPMode   = "reservation"
	DHCPModeAutoProxy       DHCPMode   = "auto-proxy"
	DHCPv6ModeStateless     DHCPv6Mode = "stateless"
	DHCPv6ModeAutoStateless DHCPv6Mode = "auto-stateless"
	DHCPv6ModeReservation   DHCPv6Mode = "reservation"
	DHCPv6ModeDerived       DHCPv6Mode = "derived"
	// isoMagicString comes from the HookOS repo and is used to patch the HookOS ISO image.
	// ref: https://github.com/tinkerbell/hook/blob/main/linuxkit-templates/hook.template.yaml
	isoMagicString = `464vn90e7rbj08xbwdjejmdf4it17c5zfzjyfhthbh19eij201hjgit021bmpdb9ctrc87x2ymc8e7icu4ffi15x1hah9iyaiz38ckyap8hwx2vt5rm44ixv4hau8iw718q5yd019um5dt2xpqqa2rjtdypzr5v1gun8un110hhwp8cex7pqrh2ivh0ynpm4zkkwc8wcn367zyethzy7q8hzudyeyzx3cgmxqbkh825gcak7kxzjbgjajwizryv7ec1xm2h0hh7pz29qmvtgfjj1vphpgq1zcbiiehv52wrjy9yq473d9t1rvryy6929nk435hfx55du3ih05kn5tju3vijreru1p6knc988d4gfdz28eragvryq5x8aibe5trxd0t6t7jwxkde34v6pj1khmp50k6qqj3nzgcfzabtgqkmeqhdedbvwf3byfdma4nkv3rcxugaj2d0ru30pa2fqadjqrtjnv8bu52xzxv7irbhyvygygxu1nt5z4fh9w1vwbdcmagep26d298zknykf2e88kumt59ab7nq79d8amnhhvbexgh48e8qc61vq2e9qkihzt1twk1ijfgw70nwizai15iqyted2dt9gfmf2gg7amzufre79hwqkddc1cd935ywacnkrnak6r7xzcz7zbmq3kt04u2hg1iuupid8rt4nyrju51e6uejb2ruu36g9aibmz3hnmvazptu8x5tyxk820g2cdpxjdij766bt2n3djur7v623a2v44juyfgz80ekgfb9hkibpxh3zgknw8a34t4jifhf116x15cei9hwch0fye3xyq0acuym8uhitu5evc4rag3ui0fny3qg4kju7zkfyy8hwh537urd5uixkzwu5bdvafz4jmv7imypj543xg5em8jk8cgk7c4504xdd5e4e71ihaumt6u5u2t1w7um92fepzae8p0vq93wdrd1756npu1pziiur1payc7kmdwyxg3hj5n4phxbc29x0tcddamjrwt260b0w`

	// Defaults consumers can use.
	DefaultTFTPAssetDir      = ""
	DefaultPXEHTTPPathPrefix = "/tftp/"
	DefaultTFFTPAnticipate   = uint(1)
	DefaultTFFTPPort         = 69
	DefaultTFFTPBlockSize    = 512
	DefaultTFFTPSinglePort   = true
	DefaultTFFTPTimeout      = 10 * time.Second
	DefaultDHCPPort          = 67
	DefaultSyslogPort        = 514
	DefaultTinkServerPort    = 42113

	IPXEBinaryPattern = `\.(efi|kpxe|pxe)$`
	IPXEScriptPattern = `(^pxelinux\.cfg/|(config|cmdline)\.txt$)`

	IPXEBinaryURI = "/ipxe/binary/"
	IPXEScriptURI = "/ipxe/script/"
	ISOURI        = "/iso/"
	ISOURIV6      = "/iso6/"
	BootstrapURI  = "/bootstrap/"
	OSIEURI       = "/images/"

	// DHCPv6ServerDUIDHashPrefix scopes derived server DUIDs to Smee DHCPv6.
	DHCPv6ServerDUIDHashPrefix = "tinkerbell:smee:dhcpv6:"
)

// fallbackDHCPv6ServerDUID is used when no configured DUID or IPv6 Tink server address is available.
var fallbackDHCPv6ServerDUID = &dhcpv6.DUIDUUID{
	UUID: [16]byte{0x8d, 0x5f, 0x4b, 0x6a, 0x7c, 0x2e, 0x49, 0x0f, 0x9a, 0x38, 0x36, 0x9d, 0x4c, 0x61, 0x2f, 0x10},
}

type DHCPMode string

func (d DHCPMode) String() string {
	return string(d)
}

func (d *DHCPMode) Set(s string) error {
	switch strings.ToLower(s) {
	case string(DHCPModeProxy), string(DHCPModeReservation), string(DHCPModeAutoProxy):
		*d = DHCPMode(s)
		return nil
	default:
		return fmt.Errorf("invalid DHCP mode: %q, must be one of [%s, %s, %s]", s, DHCPModeReservation, DHCPModeProxy, DHCPModeAutoProxy)
	}
}

func (d *DHCPMode) Type() string {
	return "dhcp-mode"
}

type DHCPv6Mode string

func (d DHCPv6Mode) String() string {
	return string(d)
}

func (d *DHCPv6Mode) Set(s string) error {
	mode := strings.ToLower(s)
	switch mode {
	case string(DHCPv6ModeStateless), string(DHCPv6ModeAutoStateless), string(DHCPv6ModeReservation), string(DHCPv6ModeDerived):
		*d = DHCPv6Mode(mode)
		return nil
	default:
		return fmt.Errorf("invalid DHCPv6 mode: %q, must be one of [%s, %s, %s, %s]", s, DHCPv6ModeStateless, DHCPv6ModeAutoStateless, DHCPv6ModeReservation, DHCPv6ModeDerived)
	}
}

func (d *DHCPv6Mode) Type() string {
	return "dhcpv6-mode"
}

// Config is the configuration for the Smee service.
type Config struct {
	// Backend is the backend to use for getting data.
	Backend BackendReader
	// Bootstrap is the configuration for serving per-host bootstrap data.
	Bootstrap Bootstrap
	// DHCP is the configuration for the DHCP service.
	DHCP DHCP
	// DHCPv6 is the configuration for the DHCPv6 service.
	DHCPv6 DHCPv6
	// IPXE is the configuration for the iPXE service.
	IPXE IPXE
	// ISO is the configuration for the ISO service.
	ISO ISO
	// OSIE is the configuration for the OSIE image service.
	OSIE OSIE
	// OTEL is the configuration for OpenTelemetry.
	OTEL OTEL
	// PXEHTTP is the configuration for serving pxelinux.cfg and the TFTP asset
	// dir over the HTTP server (for u-boot pxe-over-http).
	PXEHTTP PXEHTTP
	// Syslog is the configuration for the syslog service.
	Syslog Syslog
	// TFTP is the configuration for the TFTP service.
	TFTP TFTP
	// TinkServer is the configuration for the Tinkerbell server.
	TinkServer TinkServer
	// TLS is the configuration for TLS.
	TLS TLS
	// EnableLeaderElection gates DHCP serving behind Kubernetes leader election
	// so only a single Smee instance serves DHCP at a time. When false (or when
	// Client is nil, e.g. file/none backends) DHCP is served unconditionally.
	EnableLeaderElection bool
	// LeaderElectionNamespace is the namespace in which the leader election Lease
	// is created. When empty, the namespace is auto-detected (in-cluster).
	LeaderElectionNamespace string
	// Client is the Kubernetes client config used for leader election. When nil,
	// leader election is skipped regardless of EnableLeaderElection.
	Client *rest.Config
}

// Bind is the per-family listen address shared with every other Tinkerbell
// listener. The alias keeps existing field access compiling, but a caller that
// builds a Bind must now set Enabled: an address alone no longer serves a
// family, and Start reports the family as unserved without it.
type Bind = listener.Bind

// Bootstrap configures delivery of per-host configuration to the OS before its
// networking starts. The same archive reaches the machine two ways: written
// into the bootstrap slot of ISOs that reserve one, or fetched over HTTP as an
// extra initrd for iPXE. Enabled turns on both.
type Bootstrap struct {
	// Enabled is a flag to enable or disable serving bootstrap archives.
	Enabled bool
}

type Syslog struct {
	// V4 and V6 are the per-family listen addresses.
	V4 Bind
	V6 Bind
	// Enabled is a flag to enable or disable the syslog server.
	Enabled bool
}

type TFTP struct {
	// AssetDir is the directory from which to serve extra TFTP assets.
	AssetDir string
	// V4 and V6 are the per-family listen addresses.
	V4 Bind
	V6 Bind
	// BlockSize is the block size to use when serving TFTP requests.
	BlockSize int
	// SinglePort configures whether to use single-port TFTP mode.
	SinglePort bool
	// Anticipate is the number of packets to send before the first ACK. (Experimental)
	Anticipate uint
	// Timeout is the timeout for each serving each TFTP request.
	Timeout time.Duration
	// Enabled is a flag to enable or disable the TFTP server.
	Enabled bool
}

// PXEHTTP configures serving pxelinux.cfg and the TFTP asset directory
// (TFTP.AssetDir) over Smee's HTTP server, for clients that netboot via
// HTTP (eg. u-boot's pxe-over-http, which uses wget) using the same request
// path shapes as TFTP.
type PXEHTTP struct {
	// Enabled is a flag to enable or disable serving over HTTP.
	Enabled bool
	// PathPrefix is the URL path prefix the assets are served under.
	PathPrefix string
}

type IPXE struct {
	EmbeddedScriptPatch string
	HTTPBinaryServer    IPXEHTTPBinaryServer
	HTTPScriptServer    IPXEHTTPScriptServer

	// IPXEBinary are the options to use when serving iPXE binaries via TFTP or HTTP.
	IPXEBinary IPXEHTTPBinary
}

type IPXEHTTPBinaryServer struct {
	Enabled bool
}

type IPXEHTTPScriptServer struct {
	Enabled    bool
	Retries    int
	RetryDelay int
	// OSIEURL is the IPv4 HookOS artifact base URL rendered into iPXE scripts.
	OSIEURL *url.URL
	// OSIEURLv6 is the IPv6 HookOS artifact base URL rendered into iPXE scripts.
	OSIEURLv6 *url.URL
	// ExtraKernelArgs is appended to the kernel cmdline for IPv4 machines.
	ExtraKernelArgs []string
	// ExtraKernelArgsV6 is appended to the kernel cmdline for IPv6 machines.
	ExtraKernelArgsV6 []string
	KernelName        string
	InitrdName        string
	// BootstrapMACAddrFormat controls the MAC separator in the bootstrap archive URL.
	BootstrapMACAddrFormat constant.MACFormat
	// SyslogFQDN is the syslog hostname for IPv4 iPXE scripts and ISO images.
	// If empty, it falls back to DHCP.SyslogIP.
	SyslogFQDN string
	// SyslogFQDNV6 is the syslog hostname or IPv6 address for DHCPv6 iPXE scripts.
	// If empty, it falls back to DHCPv6.SyslogIP. Hostnames are resolved by iPXE at boot.
	SyslogFQDNV6 string
}

type DHCP struct {
	// Enabled configures whether the DHCP server is enabled.
	Enabled bool
	// EnableNetbootOptions configures whether sending netboot options is enabled.
	EnableNetbootOptions bool
	// DefaultNameServers are used when Hardware does not provide IPv4 nameservers.
	DefaultNameServers []netip.Addr
	// DefaultDomainSearchList is used when Hardware does not provide a domain search list.
	DefaultDomainSearchList []string
	// Mode determines the behavior of the DHCP server.
	// See the DHCPMode type for valid values.
	Mode DHCPMode
	// BindAddr is the local address to which to bind the DHCP server and listen for DHCP packets.
	BindAddr netip.Addr
	BindPort uint16
	// BindInterface is the local interface to which to bind the DHCP server and listen for DHCP packets.
	BindInterface string
	// BindInterfaceProvider, when set, supplies the interface to bind to instead
	// of BindInterface. It is called immediately before the DHCP socket is bound
	// and returns the interface's name together with a teardown function, which
	// runs once the socket has been closed.
	//
	// It exists so that an interface created for the DHCP server can live for
	// exactly as long as the server does. Under leader election that means it is
	// created on acquiring the Lease and removed on losing it, so an instance
	// standing by holds no interface. See setupConduit in the cmd package.
	BindInterfaceProvider func(logr.Logger) (string, func(), error)
	// IPForPacket is the IP address to use in the DHCP packet for DHCP option 54.
	IPForPacket netip.Addr
	// SyslogIP is the IP address to use in the DHCP packet for DHCP option 7.
	SyslogIP netip.Addr
	// TFTPIP is the IP address to use in the DHCP packet for DHCP option 66.
	TFTPIP netip.Addr
	// TFTPPort is the port to use in the DHCP packet for DHCP option 66.
	TFTPPort uint16
	// IPXEHTTPBinaryURL is the URL to the iPXE binary server serving via HTTP.
	IPXEHTTPBinaryURL *url.URL
	// IPXEHTTPScript is the URL to the iPXE script to use.
	IPXEHTTPScript IPXEHTTPScript
}

// DHCPv6 is the configuration for the DHCPv6 service.
type DHCPv6 struct {
	// Enabled configures whether the DHCPv6 server is enabled.
	Enabled bool
	// EnableNetbootOptions configures whether sending netboot options is enabled.
	EnableNetbootOptions bool
	// DefaultNameServers are used when Hardware does not provide IPv6 nameservers.
	DefaultNameServers []netip.Addr
	// DefaultDomainSearchList is used when Hardware does not provide a domain search list.
	DefaultDomainSearchList []string
	// Mode determines the behavior of the DHCPv6 server.
	Mode DHCPv6Mode
	// ServerDUID is the DHCPv6 server identifier encoded as raw DUID bytes in hex.
	// When empty, a DUID is automatically derived from AddrPortV6 or a built-in fallback.
	ServerDUID string
	// DerivedDirectAddressPool is an IPv6 prefix used to derive addresses for direct DHCPv6 requests.
	DerivedDirectAddressPool netip.Prefix
	// DerivedRelayAddressPrefix is the number of relay link-address prefix bits to use when deriving relay addresses.
	DerivedRelayAddressPrefix int
	// BindAddr is the local address to which to bind the DHCPv6 server and listen for DHCPv6 packets.
	BindAddr netip.Addr
	// BindPort is the local port to which to bind the DHCPv6 server.
	BindPort uint16
	// BindInterface is the local interface to which to bind the DHCPv6 server and listen for DHCPv6 packets.
	BindInterface string
	// SyslogIP is the IP address to use for the iPXE syslog setting served to DHCPv6 clients.
	SyslogIP netip.Addr
	// TFTPIP is the IP address to use in DHCPv6 boot file URLs.
	TFTPIP netip.Addr
	// TFTPPort is the port to use in DHCPv6 boot file URLs.
	TFTPPort uint16
	// IPXEHTTPBinaryURL is the URL to the iPXE binary server serving via HTTP.
	IPXEHTTPBinaryURL *url.URL
	// IPXEHTTPScript is the URL to the iPXE script to use.
	IPXEHTTPScript IPXEHTTPScript
}

type IPXEHTTPBinary struct {
	// InjectMacAddrFormat is the format to use when injecting the mac address into the iPXE binary URL.
	// Valid values are "colon", "dot", "dash", "no-delimiter", and "empty".
	// For example, colon: http://1.2.3.4/ipxe/ipxe.efi -> http://1.2.3.4/ipxe/40:15:ff:89:cc:0e/ipxe.efi
	InjectMacAddrFormat constant.MACFormat
	// IPXEArchMapping will override the default architecture to binary mapping.
	IPXEArchMapping map[iana.Arch]constant.IPXEBinary
}

type IPXEHTTPScript struct {
	URL *url.URL
	// InjectMacAddress will prepend the hardware mac address to the ipxe script URL file name.
	// For example: http://1.2.3.4/my/loc/auto.ipxe -> http://1.2.3.4/my/loc/40:15:ff:89:cc:0e/auto.ipxe
	// Setting this to false is useful when you are not using the auto.ipxe script in Smee.
	InjectMacAddress bool
}

type OTEL struct {
	Endpoint         string
	InsecureEndpoint bool
}

type ISO struct {
	Enabled           bool
	UpstreamURL       *url.URL
	PatchMagicString  string
	StaticIPAMEnabled bool
}

// OSIE holds configuration for the OSIE image service.
type OSIE struct {
	Enabled   bool
	URLPrefix string
	ImagePath string
}

type TinkServer struct {
	UseTLS      bool
	InsecureTLS bool
	// AddrPort is the IPv4 Tink server gRPC address rendered into iPXE scripts and ISOs.
	AddrPort string
	// AddrPortV6 is the IPv6 Tink server gRPC address rendered into iPXE scripts and ISOs.
	AddrPortV6 string
}

type TLS struct {
	Certs []tls.Certificate
}

// NewConfig is a constructor for the Config struct. It will set default values for the Config struct.
// Syslog and TFTP bind addresses remain unset unless provided in c.
// Boolean fields are not set-able via c. To set boolean, modify the returned Config struct.
func NewConfig(c Config) *Config {
	defaults := &Config{
		DHCP: DHCP{
			Enabled:                 true,
			EnableNetbootOptions:    true,
			DefaultNameServers:      []netip.Addr{},
			DefaultDomainSearchList: []string{},
			Mode:                    DHCPModeReservation,
			BindAddr:                netip.MustParseAddr("0.0.0.0"),
			BindPort:                DefaultDHCPPort,
			BindInterface:           "",
			IPXEHTTPBinaryURL: &url.URL{
				Scheme: schemeHTTP,
				Path:   IPXEBinaryURI,
			},
			IPXEHTTPScript: IPXEHTTPScript{
				URL: &url.URL{
					Scheme: schemeHTTP,
					Path:   path.Join(IPXEScriptURI, "auto.ipxe"),
				},
				InjectMacAddress: true,
			},
			TFTPPort: DefaultTFFTPPort,
		},
		DHCPv6: DHCPv6{
			Enabled:                   true,
			EnableNetbootOptions:      true,
			DefaultNameServers:        []netip.Addr{},
			DefaultDomainSearchList:   []string{},
			Mode:                      DHCPv6ModeStateless,
			DerivedRelayAddressPrefix: 64,
			BindAddr:                  netip.IPv6Unspecified(),
			BindPort:                  dhcpv6.DefaultServerPort,
			BindInterface:             "",
			IPXEHTTPBinaryURL: &url.URL{
				Scheme: schemeHTTP,
				Path:   IPXEBinaryURI,
			},
			IPXEHTTPScript: IPXEHTTPScript{
				URL: &url.URL{
					Scheme: schemeHTTP,
					Path:   path.Join(IPXEScriptURI, "auto6.ipxe"),
				},
				InjectMacAddress: true,
			},
			TFTPPort: DefaultTFFTPPort,
		},
		IPXE: IPXE{
			EmbeddedScriptPatch: "",
			HTTPBinaryServer: IPXEHTTPBinaryServer{
				Enabled: true,
			},
			HTTPScriptServer: IPXEHTTPScriptServer{
				Enabled:                true,
				Retries:                1,
				RetryDelay:             1,
				OSIEURL:                &url.URL{},
				OSIEURLv6:              &url.URL{},
				ExtraKernelArgs:        []string{},
				ExtraKernelArgsV6:      []string{},
				BootstrapMACAddrFormat: constant.MacAddrFormatColon,
			},
			IPXEBinary: IPXEHTTPBinary{
				InjectMacAddrFormat: constant.MacAddrFormatColon,
				IPXEArchMapping:     map[iana.Arch]constant.IPXEBinary{},
			},
		},
		ISO: ISO{
			Enabled:           false,
			UpstreamURL:       &url.URL{},
			PatchMagicString:  "",
			StaticIPAMEnabled: false,
		},
		Bootstrap: Bootstrap{
			Enabled: false,
		},
		OSIE: OSIE{
			Enabled:   true,
			URLPrefix: OSIEURI,
			ImagePath: "/var/lib/images",
		},
		OTEL: OTEL{
			Endpoint:         "",
			InsecureEndpoint: false,
		},
		PXEHTTP: PXEHTTP{
			Enabled:    false,
			PathPrefix: DefaultPXEHTTPPathPrefix,
		},
		Syslog: Syslog{
			V4:      Bind{Port: DefaultSyslogPort},
			V6:      Bind{Port: DefaultSyslogPort},
			Enabled: true,
		},
		TFTP: TFTP{
			AssetDir:   DefaultTFTPAssetDir,
			V4:         Bind{Port: DefaultTFFTPPort},
			V6:         Bind{Port: DefaultTFFTPPort},
			BlockSize:  DefaultTFFTPBlockSize,
			SinglePort: DefaultTFFTPSinglePort,
			Timeout:    DefaultTFFTPTimeout,
			Anticipate: DefaultTFFTPAnticipate,
			Enabled:    true,
		},
		TinkServer:           TinkServer{},
		EnableLeaderElection: true,
	}

	if err := mergo.Merge(defaults, &c, mergo.WithTransformers(&c)); err != nil {
		panic(fmt.Sprintf("failed to merge config: %v", err))
	}

	return defaults
}

// InitMetrics initializes only Smee's Prometheus metrics (DHCP counters,
// discover/job histograms, etc.) without initializing OpenTelemetry.
// Use this when OTel has already been initialized at a higher level (e.g.
// by the consolidated tinkerbell binary) to avoid overwriting the global
// tracer provider.
func (c *Config) InitMetrics() {
	metric.Init()
}

// BinaryHandler returns an http.Handler that serves iPXE binaries.
// Returns nil if the iPXE HTTP binary server is disabled.
func (c *Config) BinaryHandler(log logr.Logger) http.Handler {
	if !c.IPXE.HTTPBinaryServer.Enabled {
		return nil
	}
	return http.HandlerFunc(binary.Handler{Log: log, Patch: []byte(c.IPXE.EmbeddedScriptPatch)}.Handle)
}

// PXEHTTPHandler returns an http.Handler that serves pxelinux.cfg and the
// TFTP asset directory (c.TFTP.AssetDir) over HTTP, for clients that netboot
// via HTTP (eg. u-boot's pxe-over-http) using the same request path shapes as
// TFTP. Returns nil if PXE-over-HTTP serving is disabled.
//
// It reuses the same Route implementations as the TFTP server, minus the
// embedded iPXE route (iPXE binaries are already served at IPXEBinaryURI) and
// the RPi route (out of scope for u-boot).
func (c *Config) PXEHTTPHandler(log logr.Logger) http.Handler {
	if !c.PXEHTTP.Enabled {
		return nil
	}
	resolver := hardware.BackendResolver{Backend: c.Backend}
	routes := []binary.Route{ // order matters here, first match wins
		binary.PXELinuxMACRoute{Log: log, Resolver: resolver},
	}
	if c.IPXE.HTTPScriptServer.Enabled {
		// Same template fallback as the TFTP server, so pxe-over-http clients
		// get generated configs when the Hardware CRD doesn't define one.
		jh := c.newScriptHandler(log.WithName("script"))
		routes = append(routes, binary.HandlerRoute{RouteName: "pxe-template", Handler: tftphandler.HandlerFunc(jh.HandleTFTP)})
	}
	routes = append(routes, binary.DiskAssetRoute{Log: log, Dir: c.TFTP.AssetDir})
	router := binary.Router{Log: log, Routes: routes}
	return http.HandlerFunc(binary.NewHTTPHandler(log, router, c.PXEHTTP.PathPrefix).Handle)
}

// ScriptHandler returns an http.Handler that serves iPXE scripts.
// Returns nil if the iPXE HTTP script server is disabled.
func (c *Config) ScriptHandler(log logr.Logger) http.Handler {
	if !c.IPXE.HTTPScriptServer.Enabled {
		return nil
	}
	jh := c.newScriptHandler(log)
	return jh.HandlerFunc()
}

// newScriptHandler builds the shared iPXE/pxelinux script handler used by both
// the HTTP script server and the TFTP template route.
func (c *Config) newScriptHandler(log logr.Logger) script.Handler {
	jh := script.Handler{
		Logger:                log,
		Backend:               c.Backend,
		OSIEURL:               c.osieURL(),
		OSIEURLv6:             c.IPXE.HTTPScriptServer.OSIEURLv6.String(),
		ExtraKernelParams:     c.IPXE.HTTPScriptServer.ExtraKernelArgs,
		ExtraKernelParamsV6:   c.IPXE.HTTPScriptServer.ExtraKernelArgsV6,
		PublicSyslogFQDN:      c.syslogHost(),
		PublicSyslogFQDNV6:    c.syslogHostV6(),
		TinkServerTLS:         c.TinkServer.UseTLS,
		TinkServerInsecureTLS: c.TinkServer.InsecureTLS,
		TinkServerGRPCAddr:    c.TinkServer.AddrPort,
		TinkServerGRPCAddrV6:  c.TinkServer.AddrPortV6,
		IPXEScriptRetries:     c.IPXE.HTTPScriptServer.Retries,
		IPXEScriptRetryDelay:  c.IPXE.HTTPScriptServer.RetryDelay,
		StaticIPXEEnabled:     c.DHCP.Mode == DHCPModeAutoProxy,
		StaticIPXEV6Enabled:   c.DHCPv6.Enabled && c.DHCPv6.Mode == DHCPv6ModeAutoStateless,
		KernelName:            c.IPXE.HTTPScriptServer.KernelName,
		InitrdName:            c.IPXE.HTTPScriptServer.InitrdName,
	}
	if c.Bootstrap.Enabled {
		jh.BootstrapPath = BootstrapURI
		jh.BootstrapMACAddrFormat = c.IPXE.HTTPScriptServer.BootstrapMACAddrFormat
	}

	return jh
}

// TFTPHandler returns the TFTP read handler serving all of Smee's TFTP
// content. Requests are dispatched through a binary.Router chain; order
// matters, first claim wins:
//
//  1. embedded iPXE binaries (when the iPXE binary server is enabled)
//  2. per-Hardware pxelinux.cfg (PXELINUX.Config from the Hardware CRD)
//  3. per-Hardware Raspberry Pi netboot (RPI config.txt/cmdline.txt/firmware)
//  4. generated pxelinux.cfg / RPi configs from built-in templates
//     (when the iPXE script server is enabled)
//  5. OSIE images from OSIE.ImagePath (when the OSIE service is enabled)
//  6. extra assets from TFTP.AssetDir (when set)
//
// Returns nil when no route is enabled.
func (c *Config) TFTPHandler(log logr.Logger) tftphandler.Handler {
	resolver := hardware.BackendResolver{Backend: c.Backend}

	// The RPi firmware route serves from the asset dir; fall back to the OSIE
	// image path so RPi firmware works without a separate asset directory.
	assetDir := c.TFTP.AssetDir
	if assetDir == "" && c.OSIE.Enabled {
		assetDir = c.OSIE.ImagePath
	}

	var routes []binary.Route
	if c.IPXE.HTTPBinaryServer.Enabled {
		routes = append(routes, binary.EmbeddedIPXERoute{Log: log, Patch: []byte(c.IPXE.EmbeddedScriptPatch)})
	}
	routes = append(routes,
		binary.PXELinuxMACRoute{Log: log, Resolver: resolver},
		binary.RPiNetbootRoute{Log: log, Resolver: resolver, AssetDir: assetDir},
	)
	if c.IPXE.HTTPScriptServer.Enabled {
		jh := c.newScriptHandler(log.WithName("script"))
		routes = append(routes, binary.HandlerRoute{RouteName: "pxe-template", Handler: tftphandler.HandlerFunc(jh.HandleTFTP)})
	}
	if h := c.OSIETFTPHandler(log.WithName("osie")); h != nil {
		routes = append(routes, binary.HandlerRoute{RouteName: "osie-asset", Handler: h})
	}
	if c.TFTP.AssetDir != "" {
		routes = append(routes, binary.DiskAssetRoute{Log: log, Dir: c.TFTP.AssetDir})
	}
	if len(routes) == 0 {
		return nil
	}

	t := binary.TFTP{Log: log, Router: binary.Router{Log: log, Routes: routes}}
	return tftphandler.HandlerFunc(t.HandleRead)
}

// osieURL returns the effective OSIE download URL for iPXE scripts.
// When the OSIE service is enabled and the configured OSIEURL has no path,
// the OSIE URL prefix is applied so that hw.OSIE.BaseURL overrides in
// buildHook can inherit the correct path via url.Parse.
func (c *Config) osieURL() string {
	u := *c.IPXE.HTTPScriptServer.OSIEURL
	if c.OSIE.Enabled && u.Path == "" && c.OSIE.URLPrefix != "" {
		u.Path = c.OSIE.URLPrefix
	}
	return u.String()
}

// BootstrapHandler returns an http.Handler that serves per-host configuration
// archives. Returns nil if bootstrap delivery is disabled.
func (c *Config) BootstrapHandler(log logr.Logger) http.Handler {
	if !c.Bootstrap.Enabled {
		return nil
	}
	bh := bootstrap.Handler{Logger: log, Backend: c.Backend}

	return bh.HandlerFunc()
}

// syslogHost returns the host used for the syslog_host kernel parameter in iPXE scripts.
// It prefers the configured SyslogFQDN (a hostname/FQDN) and falls back to a usable DHCP
// IPv4 syslog address when no FQDN is set.
func (c *Config) syslogHost() string {
	if c.IPXE.HTTPScriptServer.SyslogFQDN != "" {
		return c.IPXE.HTTPScriptServer.SyslogFQDN
	}
	syslogIP := c.DHCP.SyslogIP
	if !syslogIP.IsValid() || !syslogIP.Is4() || syslogIP.IsUnspecified() {
		return ""
	}
	return syslogIP.String()
}

// syslogHostV6 returns the host used for the syslog_host kernel parameter in
// IPv6 iPXE scripts. It prefers SyslogFQDNV6 and falls back to a usable DHCPv6
// syslog address. The IPv4 syslog configuration is never used here.
func (c *Config) syslogHostV6() string {
	if c.IPXE.HTTPScriptServer.SyslogFQDNV6 != "" {
		return c.IPXE.HTTPScriptServer.SyslogFQDNV6
	}
	syslogIP := c.DHCPv6.SyslogIP
	if !syslogIP.IsValid() || !syslogIP.Is6() || syslogIP.Is4In6() || syslogIP.IsUnspecified() {
		return ""
	}
	return syslogIP.String()
}

// ISOHandler returns an http.Handler that serves ISO images patched with IPv4 endpoints.
// Returns nil, nil if the ISO server is disabled.
func (c *Config) ISOHandler(log logr.Logger) (http.Handler, error) {
	return c.newISOHandler(log, c.syslogHost(), c.TinkServer.AddrPort, c.IPXE.HTTPScriptServer.ExtraKernelArgs, c.ISO.StaticIPAMEnabled)
}

// ISOHandlerV6 returns an http.Handler that serves ISO images patched with IPv6 endpoints.
// Static IPAM is never applied: the ipam kernel parameter it builds carries an
// IPv4 address, netmask, and gateway.
// Returns nil, nil if the ISO server is disabled.
func (c *Config) ISOHandlerV6(log logr.Logger) (http.Handler, error) {
	return c.newISOHandler(log, c.syslogHostV6(), c.TinkServer.AddrPortV6, c.IPXE.HTTPScriptServer.ExtraKernelArgsV6, false)
}

func (c *Config) newISOHandler(log logr.Logger, syslogHost, tinkServerGRPCAddr string, extraKernelArgs []string, staticIPAMEnabled bool) (http.Handler, error) {
	if !c.ISO.Enabled {
		return nil, nil
	}
	ih := iso.Handler{
		Logger:  log,
		Backend: c.Backend,
		Patch: iso.Patch{
			KernelParams: iso.KernelParams{
				ExtraParams:        extraKernelArgs,
				Syslog:             syslogHost,
				TinkServerTLS:      c.TinkServer.UseTLS,
				TinkServerGRPCAddr: tinkServerGRPCAddr,
			},
			MagicString: func() string {
				if c.ISO.PatchMagicString == "" {
					return isoMagicString
				}
				return c.ISO.PatchMagicString
			}(),
			SourceISO:         c.ISO.UpstreamURL.String(),
			StaticIPAMEnabled: staticIPAMEnabled,
		},
		BootstrapEnabled: c.Bootstrap.Enabled,
	}
	h, err := ih.HandlerFunc()
	if err != nil {
		return nil, fmt.Errorf("failed to create iso handler: %w", err)
	}
	return h, nil
}

// OSIEHandler returns an http.Handler that serves OSIE files from the filesystem.
// Returns nil, nil if the OSIE service is disabled.
func (c *Config) OSIEHandler() (http.Handler, error) {
	if !c.OSIE.Enabled {
		return nil, nil
	}
	oc := osie.NewConfig(
		osie.WithURLPrefix(c.OSIE.URLPrefix),
		osie.WithImagePath(c.OSIE.ImagePath),
	)
	return oc.Handle()
}

// OSIETFTPHandler returns a TFTP handler that serves OSIE files.
// Returns nil if the OSIE service is disabled.
func (c *Config) OSIETFTPHandler(log logr.Logger) tftphandler.Handler {
	if !c.OSIE.Enabled {
		return nil
	}
	oc := osie.NewConfig(
		osie.WithURLPrefix(c.OSIE.URLPrefix),
		osie.WithImagePath(c.OSIE.ImagePath),
	)
	return oc.TFTPHandler(log)
}

// Start will run Smee non-HTTP services (DHCP, TFTP, syslog).
// HTTP serving is handled externally by the HTTP server.
// runSyslogServer starts the syslog receiver bound to addr and blocks until it
// stops, returning any error encountered while starting or running it.
func runSyslogServer(ctx context.Context, log logr.Logger, addr string) error {
	r, err := syslog.StartReceiver(ctx, log, addr, 1)
	if err != nil {
		log.Error(err, "syslog server failure")
		return err
	}
	<-r.Done()
	if err := r.Err(); err != nil {
		log.Error(err, "syslog server failure")
		return err
	}
	log.Info("syslog server stopped")
	return nil
}

// enabledBinds returns the listen address of every enabled family, failing when
// an enabled family has no usable address.
func enabledBinds(service string, v4Bind, v6Bind Bind) ([]netip.AddrPort, error) {
	var addrs []netip.AddrPort
	for _, fb := range []struct {
		family string
		bind   Bind
	}{{"IPv4", v4Bind}, {"IPv6", v6Bind}} {
		if !fb.bind.Enabled {
			continue
		}
		if !fb.bind.Addr.IsValid() {
			return nil, fmt.Errorf("%s %s is enabled but has no bind address", service, fb.family)
		}
		// Port 0 binds an ephemeral port, which nothing can be told to reach.
		if fb.bind.Port == 0 {
			return nil, fmt.Errorf("%s %s is enabled but has no bind port", service, fb.family)
		}
		addrs = append(addrs, netip.AddrPortFrom(fb.bind.Addr, fb.bind.Port))
	}

	return addrs, nil
}

func (c *Config) Start(ctx context.Context, log logr.Logger) error {
	if c.Backend == nil {
		return errors.New("no backend provided")
	}
	if c.noServicesEnabled() {
		return errors.New("all Smee services are disabled (DHCP, DHCPv6, TFTP, syslog, iPXE binary, iPXE script, ISO)")
	}

	// Every fallible step runs before the first goroutine exists. Returning once
	// one is running skips g.Wait, leaving those services serving behind the
	// error until the caller happens to cancel ctx.
	services, err := c.services(log)
	if err != nil {
		return err
	}

	g, ctx := errgroup.WithContext(ctx)
	for _, svc := range services {
		log.Info("starting "+svc.name, svc.logKV...)
		g.Go(func() error {
			return svc.run(ctx)
		})
	}

	if err := g.Wait(); err != nil && !errors.Is(err, context.Canceled) {
		return fmt.Errorf("failed running all Smee services: %w", err)
	}
	log.Info("smee is shutting down", "reason", ctx.Err())
	return nil
}

// service is one listener ready to run, with everything that could fail already
// resolved.
type service struct {
	name  string
	logKV []any
	run   func(context.Context) error
}

func (c *Config) services(log logr.Logger) ([]service, error) {
	var services []service

	if c.Syslog.Enabled {
		addrs, err := enabledBinds("syslog", c.Syslog.V4, c.Syslog.V6)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, errors.New("syslog is enabled but no address family is served")
		}
		for _, addr := range addrs {
			services = append(services, service{
				name:  "syslog server",
				logKV: []any{"bindAddr", addr.String()},
				run: func(ctx context.Context) error {
					return runSyslogServer(ctx, log, addr.String())
				},
			})
		}
	}

	if c.TFTP.Enabled {
		addrs, err := enabledBinds("TFTP", c.TFTP.V4, c.TFTP.V6)
		if err != nil {
			return nil, err
		}
		if len(addrs) == 0 {
			return nil, errors.New("TFTP is enabled but no address family is served")
		}
		tftpLog := log.WithName("tftp")
		if h := c.TFTPHandler(tftpLog); h == nil {
			tftpLog.Info("no tftp routes enabled; not starting tftp server")
		} else {
			for _, addrPort := range addrs {
				// The pkg/tftp transport adds the transfer hook and anticipate
				// window; the route chain in TFTPHandler decides what is served.
				mux := tftpserver.NewServeMux()
				mux.SetLogger(tftpLog)
				mux.SetDefaultHandler(h)
				srv := &tftpserver.Config{
					Anticipate:       c.TFTP.Anticipate,
					BlockSize:        c.TFTP.BlockSize,
					EnableSinglePort: c.TFTP.SinglePort,
					Timeout:          c.TFTP.Timeout,
				}
				services = append(services, service{
					name:  "tftp server",
					logKV: []any{"bindAddr", addrPort.String()},
					run: func(ctx context.Context) error {
						return srv.Serve(ctx, tftpLog, addrPort.String(), mux)
					},
				})
			}
		}
	}

	if c.DHCP.Enabled {
		dh, err := c.dhcpHandler(log)
		if err != nil {
			return nil, fmt.Errorf("failed to create dhcp listener: %w", err)
		}
		dhcpAddrPort := netip.AddrPortFrom(c.DHCP.BindAddr, c.DHCP.BindPort)
		if !dhcpAddrPort.IsValid() {
			return nil, fmt.Errorf("invalid DHCP bind address: IP: %v, Port: %v", dhcpAddrPort.Addr(), dhcpAddrPort.Port())
		}
		services = append(services, service{
			name:  "dhcp server",
			logKV: []any{"bindAddr", dhcpAddrPort.String()},
			run: func(ctx context.Context) error {
				// Leader election ensures only a single Smee instance serves DHCP at a
				// time. Two servers answering one broadcast domain race each other, and
				// a client acts on whichever reply arrives first.
				if c.EnableLeaderElection && c.Client != nil {
					return c.serveDHCPWithLeaderElection(ctx, log.WithName("leaderelection"), dh, dhcpAddrPort)
				}
				return c.serveDHCP(ctx, log, dh, dhcpAddrPort)
			},
		})
	}

	if c.DHCPv6.Enabled {
		dh, err := c.dhcpv6Handler(log)
		if err != nil {
			return nil, fmt.Errorf("failed to create dhcpv6 listener: %w", err)
		}
		addr := netip.AddrPortFrom(c.DHCPv6.BindAddr, c.DHCPv6.BindPort)
		if !addr.IsValid() {
			return nil, fmt.Errorf("invalid DHCPv6 bind address: IP: %v, Port: %v", addr.Addr(), addr.Port())
		}
		for _, bindInterface := range dhcpv6BindInterfaces(c.DHCPv6.BindInterface) {
			services = append(services, service{
				name:  "dhcpv6 server",
				logKV: []any{"bindAddr", addr.String(), "bindInterface", bindInterface},
				run: func(ctx context.Context) error {
					ds := serverv6.NewServer(bindInterface, net.UDPAddrFromAddrPort(addr), dh)
					ds.SetLogger(log)
					defer ds.Close()

					return ds.Serve(ctx)
				},
			})
		}
	}

	return services, nil
}

func dhcpv6BindInterfaces(bindInterface string) []string {
	if strings.TrimSpace(bindInterface) == "" {
		return []string{""}
	}

	interfaces := strings.Split(bindInterface, ",")
	out := make([]string, 0, len(interfaces))
	for _, iface := range interfaces {
		iface = strings.TrimSpace(iface)
		if iface != "" {
			out = append(out, iface)
		}
	}
	if len(out) == 0 {
		return []string{""}
	}

	return out
}

// serveDHCP binds a UDP listener and serves DHCP requests until ctx is
// cancelled. Cancelling ctx closes the listener and returns cleanly.
func (c *Config) serveDHCP(ctx context.Context, log logr.Logger, dh server.Handler, addrPort netip.AddrPort) error {
	iface := c.DHCP.BindInterface
	if provide := c.DHCP.BindInterfaceProvider; provide != nil {
		name, teardown, err := provide(log)
		if err != nil {
			return fmt.Errorf("preparing the dhcp bind interface: %w", err)
		}
		// Deferred so that the interface outlives the listener bound to it and is
		// removed only once that listener has closed. Under leader election
		// leadDHCP waits for this function to return before campaigning again, so
		// the interface is always gone before the next acquisition.
		defer teardown()
		iface = name
	}

	conn, err := server4.NewIPv4UDPConn(iface, net.UDPAddrFromAddrPort(addrPort))
	if err != nil {
		return err
	}
	defer conn.Close()

	ds := &server.DHCP{Logger: log, Conn: conn, Handlers: []server.Handler{dh}}
	return ds.Serve(ctx)
}

// serveDHCPWithLeaderElection serves DHCP only while this instance holds the
// Kubernetes Lease named dhcpLeaderElectionID, campaigning for it in a loop.
//
// Losing the Lease stops the DHCP server and closes its socket, after which
// this instance returns to standby and waits to acquire it again. Losing the
// Lease is deliberately not an error: DHCP is the only leader-elected service
// in this binary, so treating it as fatal would take HTTP, TFTP, the Tink
// server and the controllers down with it, and a Lease that flaps would put the
// whole process into CrashLoopBackOff. This returns only when ctx is cancelled
// or the DHCP server itself fails.
//
// Where BindInterfaceProvider is set, the interface it creates is bound to this
// cycle: made on acquiring the Lease and removed on losing it, so an instance
// standing by holds no interface on the physical network.
func (c *Config) serveDHCPWithLeaderElection(ctx context.Context, log logr.Logger, dh server.Handler, addrPort netip.AddrPort) error {
	namespace := c.LeaderElectionNamespace
	if namespace == "" {
		ns, err := os.ReadFile(serviceAccountNamespaceFile)
		if err != nil {
			return fmt.Errorf("determining dhcp leader election namespace: %w", err)
		}
		namespace = strings.TrimSpace(string(ns))
	}

	hostname, err := os.Hostname()
	if err != nil {
		return fmt.Errorf("determining dhcp leader election identity: %w", err)
	}
	// The UUID distinguishes this process from an earlier one on the same pod
	// that may not have fully exited yet.
	identity := hostname + "_" + string(k8suuid.NewUUID())

	// The renew deadline caps the client timeout, so one hung API request cannot
	// by itself cost this instance the Lease.
	lock, err := resourcelock.NewFromKubeconfig(
		resourcelock.LeasesResourceLock,
		namespace,
		dhcpLeaderElectionID,
		resourcelock.ResourceLockConfig{Identity: identity},
		c.Client,
		dhcpRenewDeadline,
	)
	if err != nil {
		return fmt.Errorf("creating dhcp leader election lock: %w", err)
	}

	log.Info("waiting to acquire dhcp leadership",
		"lease", dhcpLeaderElectionID, "namespace", namespace, "identity", identity)

	for ctx.Err() == nil {
		if err := c.leadDHCP(ctx, log, dh, addrPort, lock); err != nil {
			return err
		}
	}

	return nil
}

// leadDHCP runs one leadership cycle: campaign for the Lease, serve DHCP while
// it is held, and return once it is lost or ctx is cancelled. It returns an
// error only if the DHCP server itself failed.
func (c *Config) leadDHCP(ctx context.Context, log logr.Logger, dh server.Handler, addrPort netip.AddrPort, lock resourcelock.Interface) error {
	// Cancelling runCtx ends the campaign, so a DHCP failure unrelated to
	// leadership (failing to bind, say) stops rather than being retried forever.
	runCtx, endCampaign := context.WithCancel(ctx)
	defer endCampaign()

	var (
		led    = make(chan struct{})
		served = make(chan error, 1)
		le     *leaderelection.LeaderElector
		err    error
	)

	le, err = leaderelection.NewLeaderElector(leaderelection.LeaderElectionConfig{
		Lock:            lock,
		LeaseDuration:   dhcpLeaseDuration,
		RenewDeadline:   dhcpRenewDeadline,
		RetryPeriod:     dhcpRetryPeriod,
		ReleaseOnCancel: true,
		Name:            dhcpLeaderElectionID,
		Callbacks: leaderelection.LeaderCallbacks{
			OnStartedLeading: func(leaderCtx context.Context) {
				close(led)
				log.Info("acquired dhcp leadership, starting dhcp server", "bindAddr", addrPort)

				serveCtx, stopServing := context.WithCancel(leaderCtx)
				defer stopServing()
				go watchDHCPLease(serveCtx, log, le, stopServing)

				if err := c.serveDHCP(serveCtx, log, dh, addrPort); err != nil && !errors.Is(err, context.Canceled) {
					endCampaign()
					served <- fmt.Errorf("dhcp server failed: %w", err)

					return
				}
				served <- nil
			},
			OnStoppedLeading: func() {
				// Also called when the campaign ends without ever leading.
				select {
				case <-led:
					log.Info("lost dhcp leadership, stopped serving dhcp, standing by")
				default:
				}
			},
		},
	})
	if err != nil {
		return fmt.Errorf("creating dhcp leader elector: %w", err)
	}

	le.Run(runCtx)

	// Run returns as soon as leadership ends, without waiting for
	// OnStartedLeading to unwind. Wait for serveDHCP to return, and so for its
	// socket to be closed, before campaigning again: the DHCP listener sets
	// SO_REUSEPORT, so a second bind would otherwise quietly succeed alongside
	// the first and this instance would answer twice.
	select {
	case <-led:
		return <-served
	default:
		return nil
	}
}

// watchDHCPLease stops the DHCP server as soon as the Lease can no longer be
// proven held, instead of waiting for client-go to unwind.
//
// client-go cancels the leader context only after its renew loop has given up
// and its release call has returned. That release is a blocking API call, so
// when the API server is unreachable — the very case in which the Lease is
// being lost — it runs until the client timeout. The delay can carry this
// instance past the point where a challenger takes over, leaving two instances
// answering DHCP at once. Check reports an error once the last successful
// renewal is older than LeaseDuration plus the given tolerance, so a negative
// tolerance brings that forward to the renew deadline.
func watchDHCPLease(ctx context.Context, log logr.Logger, le *leaderelection.LeaderElector, stopServing func()) {
	ticker := time.NewTicker(dhcpRetryPeriod)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if err := le.Check(dhcpRenewDeadline - dhcpLeaseDuration); err != nil {
				log.Info("dhcp lease is no longer renewable, stopping dhcp server", "err", err)
				stopServing()

				return
			}
		}
	}
}

func (c *Config) dhcpHandler(log logr.Logger) (server.Handler, error) {
	// 1. create the handler
	// 2. create the backend
	// 3. add the backend to the handler
	tftpIP := netip.AddrPortFrom(c.DHCP.TFTPIP, c.DHCP.TFTPPort)
	if !tftpIP.IsValid() {
		return nil, fmt.Errorf("invalid TFTP bind address: IP: %v, Port: %v", tftpIP.Addr(), tftpIP.Port())
	}

	httpBinaryURL := *c.DHCP.IPXEHTTPBinaryURL

	ipxeScript, err := ipxeScriptURLBuilderDHCPv4(c.DHCP.IPXEHTTPScript)
	if err != nil {
		return nil, err
	}

	switch c.DHCP.Mode {
	case DHCPModeReservation:
		dh := &reservation.Handler{
			Backend: c.Backend,
			IPAddr:  c.DHCP.IPForPacket,
			Log:     log,
			Netboot: reservation.Netboot{
				IPXEBinServerTFTP:   tftpIP,
				IPXEBinServerHTTP:   &httpBinaryURL,
				IPXEScriptURL:       ipxeScript,
				Enabled:             c.DHCP.EnableNetbootOptions,
				InjectMacAddrFormat: c.IPXE.IPXEBinary.InjectMacAddrFormat,
				IPXEArchMapping:     c.IPXE.IPXEBinary.IPXEArchMapping,
			},
			OTELEnabled: true,
			SyslogAddr:  c.DHCP.SyslogIP,
			DNSDefaults: c.dhcpDNSDefaults(),
		}
		return dh, nil
	case DHCPModeProxy:
		dh := &proxy.Handler{
			Backend: c.Backend,
			IPAddr:  c.DHCP.IPForPacket,
			Log:     log,
			Netboot: proxy.Netboot{
				IPXEBinServerTFTP:   tftpIP,
				IPXEBinServerHTTP:   &httpBinaryURL,
				IPXEScriptURL:       ipxeScript,
				Enabled:             c.DHCP.EnableNetbootOptions,
				InjectMacAddrFormat: c.IPXE.IPXEBinary.InjectMacAddrFormat,
				IPXEArchMapping:     c.IPXE.IPXEBinary.IPXEArchMapping,
			},
			OTELEnabled:      true,
			AutoProxyEnabled: false,
		}
		return dh, nil
	case DHCPModeAutoProxy:
		dh := &proxy.Handler{
			Backend: c.Backend,
			IPAddr:  c.DHCP.IPForPacket,
			Log:     log,
			Netboot: proxy.Netboot{
				IPXEBinServerTFTP:   tftpIP,
				IPXEBinServerHTTP:   &httpBinaryURL,
				IPXEScriptURL:       ipxeScript,
				Enabled:             c.DHCP.EnableNetbootOptions,
				InjectMacAddrFormat: c.IPXE.IPXEBinary.InjectMacAddrFormat,
				IPXEArchMapping:     c.IPXE.IPXEBinary.IPXEArchMapping,
			},
			OTELEnabled:      true,
			AutoProxyEnabled: true,
		}
		return dh, nil
	}

	return nil, errors.New("invalid dhcp mode")
}

func (c *Config) dhcpv6Handler(log logr.Logger) (serverv6.Handler, error) {
	var bootURLSource dhcpv6BootURLSource = v6.DisabledNetboot{}

	if c.DHCPv6.EnableNetbootOptions {
		netboot, err := v6.NewNetboot(v6.NetbootConfig{
			IPXEBinServerTFTP:   netip.AddrPortFrom(c.DHCPv6.TFTPIP, c.DHCPv6.TFTPPort),
			IPXEBinServerHTTP:   c.DHCPv6.IPXEHTTPBinaryURL,
			IPXEScriptURL:       c.DHCPv6.IPXEHTTPScript.URL,
			InjectMacAddress:    c.DHCPv6.IPXEHTTPScript.InjectMacAddress,
			InjectMacAddrFormat: c.IPXE.IPXEBinary.InjectMacAddrFormat,
			IPXEArchMapping:     c.IPXE.IPXEBinary.IPXEArchMapping,
		})
		if err != nil {
			return nil, fmt.Errorf("invalid DHCPv6 netboot configuration: %w", err)
		}
		bootURLSource = netboot
	}

	serverID, err := dhcpv6ServerDUID(c.DHCPv6.ServerDUID, c.TinkServer.AddrPortV6)
	if err != nil {
		return nil, err
	}
	dnsDefaults := c.dhcpv6DNSDefaults()
	statelessConfig := statelessv6.Config{
		Backend:       c.Backend,
		DNSDefaults:   dnsDefaults,
		Log:           log,
		BootURLSource: bootURLSource,
		OTELEnabled:   true,
		ServerID:      serverID,
	}
	reservationConfig := reservationv6.Config{
		Backend:       c.Backend,
		DNSDefaults:   dnsDefaults,
		Log:           log,
		BootURLSource: bootURLSource,
		OTELEnabled:   true,
		ServerID:      serverID,
	}
	newReservationHandler := func(config reservationv6.Config) (serverv6.Handler, error) {
		informationRequestHandler, err := statelessv6.New(statelessConfig)
		if err != nil {
			return nil, fmt.Errorf("construct DHCPv6 information-request handler: %w", err)
		}
		config.InformationRequestHandler = informationRequestHandler
		return reservationv6.New(config)
	}

	constructors := map[DHCPv6Mode]func() (serverv6.Handler, error){
		DHCPv6ModeStateless: func() (serverv6.Handler, error) {
			return statelessv6.New(statelessConfig)
		},
		DHCPv6ModeAutoStateless: func() (serverv6.Handler, error) {
			config := statelessConfig
			config.AutoStatelessEnabled = true
			return statelessv6.New(config)
		},
		DHCPv6ModeReservation: func() (serverv6.Handler, error) {
			return newReservationHandler(reservationConfig)
		},
		DHCPv6ModeDerived: func() (serverv6.Handler, error) {
			config := reservationConfig
			config.Derived = &reservationv6.DerivedConfig{
				DirectAddressPool:  c.DHCPv6.DerivedDirectAddressPool,
				RelayAddressPrefix: c.DHCPv6.DerivedRelayAddressPrefix,
			}
			return newReservationHandler(config)
		},
	}

	constructor, ok := constructors[c.DHCPv6.Mode]
	if !ok {
		return nil, errors.New("invalid dhcpv6 mode")
	}
	handler, err := constructor()
	if err != nil {
		return nil, fmt.Errorf("invalid DHCPv6 %s handler configuration: %w", c.DHCPv6.Mode, err)
	}
	return handler, nil
}

func (c *Config) dhcpDNSDefaults() reservation.DNSDefaults {
	defaults := reservation.DNSDefaults{
		DomainSearch: c.DHCP.DefaultDomainSearchList,
		NameServers:  make([]net.IP, 0, len(c.DHCP.DefaultNameServers)),
	}
	for _, addr := range c.DHCP.DefaultNameServers {
		if addr.Is4() {
			defaults.NameServers = append(defaults.NameServers, net.IP(addr.AsSlice()))
		}
	}

	return defaults
}

func (c *Config) dhcpv6DNSDefaults() v6.DNSDefaults {
	defaults := v6.DNSDefaults{
		DomainSearch: c.DHCPv6.DefaultDomainSearchList,
		NameServers:  make([]net.IP, 0, len(c.DHCPv6.DefaultNameServers)),
	}
	for _, addr := range c.DHCPv6.DefaultNameServers {
		if addr.Is6() {
			defaults.NameServers = append(defaults.NameServers, net.IP(addr.AsSlice()))
		}
	}

	return defaults
}

func dhcpv6ServerDUID(configuredDUID, tinkServerAddrPortV6 string) (dhcpv6.DUID, error) {
	if configuredDUID != "" {
		duid, err := parseDHCPv6ServerDUID(configuredDUID)
		if err != nil {
			return nil, err
		}
		return duid, nil
	}

	addrPort, err := netip.ParseAddrPort(tinkServerAddrPortV6)
	if err == nil {
		if !addrPort.Addr().Is6() || addrPort.Addr().Is4In6() {
			return fallbackDHCPv6ServerDUID, nil
		}

		// UUIDv5 preserves deterministic derivation while setting the RFC 4122 version and variant bits.
		id := uuid.NewSHA1(uuid.NameSpaceURL, []byte(DHCPv6ServerDUIDHashPrefix+addrPort.Addr().String()))
		return &dhcpv6.DUIDUUID{UUID: id}, nil
	}

	return fallbackDHCPv6ServerDUID, nil
}

func parseDHCPv6ServerDUID(s string) (dhcpv6.DUID, error) {
	normalized := strings.NewReplacer(":", "", "-", "", " ", "").Replace(strings.TrimSpace(s))
	if normalized == "" {
		return nil, errors.New("invalid DHCPv6 server DUID: empty value")
	}
	if len(normalized)%2 != 0 {
		return nil, fmt.Errorf("invalid DHCPv6 server DUID %q: hex value must have an even number of digits", s)
	}
	raw, err := hex.DecodeString(normalized)
	if err != nil {
		return nil, fmt.Errorf("invalid DHCPv6 server DUID %q: %w", s, err)
	}
	duid, err := dhcpv6.DUIDFromBytes(raw)
	if err != nil {
		return nil, fmt.Errorf("invalid DHCPv6 server DUID %q: %w", s, err)
	}
	return duid, nil
}

func ipxeScriptURLBuilderDHCPv4(ipxeHTTPScript IPXEHTTPScript) (func(*dhcpv4.DHCPv4) *url.URL, error) {
	ipxeScriptByMAC, err := ipxeScriptURLBuilder(ipxeHTTPScript)
	if err != nil {
		return nil, err
	}

	ipxeScript := func(d *dhcpv4.DHCPv4) *url.URL {
		if d == nil {
			return ipxeScriptByMAC(nil)
		}
		return ipxeScriptByMAC(d.ClientHWAddr)
	}

	return ipxeScript, nil
}

func ipxeScriptURLBuilder(ipxeHTTPScript IPXEHTTPScript) (func(net.HardwareAddr) *url.URL, error) {
	httpScriptURL := ipxeHTTPScript.URL
	if httpScriptURL == nil {
		return nil, errors.New("http ipxe script url is required")
	}
	if _, err := url.Parse(httpScriptURL.String()); err != nil {
		return nil, fmt.Errorf("invalid http ipxe script url: %w", err)
	}

	f := func(net.HardwareAddr) *url.URL {
		return httpScriptURL
	}
	if ipxeHTTPScript.InjectMacAddress {
		f = func(mac net.HardwareAddr) *url.URL {
			if mac == nil {
				return httpScriptURL
			}
			u := *httpScriptURL
			p := path.Base(u.Path)
			u.Path = path.Join(path.Dir(u.Path), mac.String(), p)
			return &u
		}
	}

	return f, nil
}

// Transformer for merging the netip.IPPort and logr.Logger structs.
func (c *Config) Transformer(typ reflect.Type) func(dst, src reflect.Value) error {
	var zeroUint16 uint16
	var zeroInt int
	var zeroDuration time.Duration
	switch typ {
	case reflect.TypeOf(logr.Logger{}):
		return func(dst, src reflect.Value) error {
			if dst.CanSet() {
				isZero := src.MethodByName("GetSink")
				result := isZero.Call(nil)
				if result[0].IsNil() {
					dst.Set(src)
				}
			}
			return nil
		}
	case reflect.TypeOf(netip.AddrPort{}):
		return func(dst, src reflect.Value) error {
			if dst.CanSet() {
				v, ok := src.Interface().(netip.AddrPort)
				if ok && (v != netip.AddrPort{}) {
					dst.Set(src)
				}
			}
			return nil
		}
	case reflect.TypeOf(netip.Addr{}):
		return func(dst, src reflect.Value) error {
			if dst.CanSet() {
				v, ok := src.Interface().(netip.Addr)
				if ok && (v.Compare(netip.Addr{}) != 0) {
					dst.Set(src)
				}
			}
			return nil
		}
	case reflect.TypeOf(zeroUint16):
		return func(dst, src reflect.Value) error {
			if dst.CanSet() {
				v, ok := src.Interface().(uint16)
				if ok && v != 0 {
					dst.Set(src)
				}
			}
			return nil
		}
	case reflect.TypeOf(zeroInt):
		return func(dst, src reflect.Value) error {
			if dst.CanSet() {
				v, ok := src.Interface().(int)
				if ok && v != 0 {
					dst.Set(src)
				}
			}
			return nil
		}
	case reflect.TypeOf(zeroDuration):
		return func(dst, src reflect.Value) error {
			if dst.CanSet() {
				v, ok := src.Interface().(time.Duration)
				if ok && v != 0 {
					dst.Set(src)
				}
			}
			return nil
		}
	}
	return nil
}

func (c *Config) noServicesEnabled() bool {
	return !c.DHCP.Enabled && !c.DHCPv6.Enabled && !c.TFTP.Enabled && !c.Syslog.Enabled && !c.ISO.Enabled && !c.IPXE.HTTPBinaryServer.Enabled && !c.IPXE.HTTPScriptServer.Enabled && !c.PXEHTTP.Enabled
}
