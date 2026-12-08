package reservation

// The golden test of the port to upstream's v1alpha2 Hardware: what Smee serves for a Hardware has to stay
// what the fork served before the port. The helper below is the code that captured testdata/hardware-bmc.golden.json
// from the fork at 8c090ce5; only the Hardware it reads changed.
import (
	"context"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"sort"
	"sync"
	"testing"

	"github.com/go-logr/logr"
	"github.com/google/go-cmp/cmp"
	"github.com/insomniacslk/dhcp/dhcpv4"
	"github.com/insomniacslk/dhcp/iana"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/pkg/data"
	"github.com/tinkerbell/tinkerbell/smee/internal/dhcp"
	"github.com/tinkerbell/tinkerbell/smee/internal/hardware"
	"github.com/tinkerbell/tinkerbell/smee/internal/ipxe/script"
	"github.com/tinkerbell/tinkerbell/smee/internal/metric"
)

var metricsOnce sync.Once

const goldenMAC = "00:11:22:33:44:55"

type goldenBackend struct{ hw *v1alpha2.Hardware }

func (b goldenBackend) FilterHardware(context.Context, data.HardwareFilter) (*v1alpha2.Hardware, error) {
	return b.hw, nil
}

// goldenOffer is what a DHCPv4 offer says that an operator can see.
type goldenOffer struct {
	YourIP     string            `json:"yiaddr"`
	NextServer string            `json:"siaddr"`
	BootFile   string            `json:"bootfileHeader"`
	Netmask    string            `json:"netmask"`
	Router     []string          `json:"router"`
	DNS        []string          `json:"dns"`
	NTP        []string          `json:"ntp"`
	Lease      string            `json:"lease"`
	Hostname   string            `json:"hostname"`
	DomainName string            `json:"domainName"`
	Broadcast  string            `json:"broadcast"`
	Options    map[string]string `json:"options"`
}

type goldenDHCP struct {
	*dhcp.DHCP
	Netmask string `json:"netmaskString"`
}

type goldenDoc struct {
	AgentID string                 `json:"agentID"`
	DHCPv4  goldenDHCP             `json:"dhcpv4"`
	DHCPv6  goldenDHCP             `json:"dhcpv6"`
	Netboot *dhcp.Netboot          `json:"netboot"`
	Info    hardware.Info          `json:"hardwareInfo"`
	Offers  map[string]goldenOffer `json:"offers"`
	Scripts map[string]string      `json:"ipxeScripts"`
}

func ips(in []net.IP) []string {
	out := []string{}
	for _, i := range in {
		out = append(out, i.String())
	}
	return out
}

func goldenFor(t *testing.T, hw *v1alpha2.Hardware) goldenDoc {
	t.Helper()
	ctx := context.Background()
	mac, _ := net.ParseMAC(goldenMAC)
	conv, err := dhcp.ConvertByMac(ctx, mac, hw)
	if err != nil {
		t.Fatal(err)
	}
	mk := func(d *dhcp.DHCP) goldenDHCP {
		g := goldenDHCP{DHCP: d}
		if d != nil {
			g.Netmask = net.IP(d.SubnetMask).String()
		}
		return g
	}
	info, err := hardware.GetByMac(ctx, mac, goldenBackend{hw})
	if err != nil {
		t.Fatal(err)
	}
	doc := goldenDoc{AgentID: conv.AgentID, DHCPv4: mk(conv.DHCP), DHCPv6: mk(conv.DHCPv6), Netboot: conv.Netboot, Info: info, Offers: map[string]goldenOffer{}, Scripts: map[string]string{}}

	tftp := netip.MustParseAddrPort("192.168.2.4:69")
	httpBin, _ := url.Parse("http://192.168.2.4:8080/")
	h := &Handler{
		Log:     logr.Discard(),
		Backend: goldenBackend{hw},
		IPAddr:  netip.MustParseAddr("192.168.2.2"),
		Netboot: Netboot{
			Enabled:           true,
			IPXEBinServerTFTP: tftp,
			IPXEBinServerHTTP: httpBin,
			IPXEScriptURL:     func(*dhcpv4.DHCPv4) *url.URL { u, _ := url.Parse("http://192.168.2.4:8080/auto.ipxe"); return u },
			UserClass:         "Tinkerbell",
		},
	}
	clients := map[string][]dhcpv4.Modifier{
		"uefi-pxe":  {dhcpv4.WithOption(dhcpv4.OptClassIdentifier("PXEClient:Arch:00007:UNDI:003016")), dhcpv4.WithOption(dhcpv4.OptClientArch(iana.EFI_X86_64)), dhcpv4.WithGeneric(dhcpv4.OptionClientNetworkInterfaceIdentifier, []byte{1, 3, 16})},
		"bios-pxe":  {dhcpv4.WithOption(dhcpv4.OptClassIdentifier("PXEClient:Arch:00000:UNDI:002001")), dhcpv4.WithOption(dhcpv4.OptClientArch(iana.INTEL_X86PC)), dhcpv4.WithGeneric(dhcpv4.OptionClientNetworkInterfaceIdentifier, []byte{1, 2, 1})},
		"uefi-ipxe": {dhcpv4.WithOption(dhcpv4.OptClassIdentifier("PXEClient:Arch:00007:UNDI:003016")), dhcpv4.WithOption(dhcpv4.OptClientArch(iana.EFI_X86_64)), dhcpv4.WithGeneric(dhcpv4.OptionClientNetworkInterfaceIdentifier, []byte{1, 3, 16}), dhcpv4.WithOption(dhcpv4.OptUserClass("Tinkerbell"))},
		"uefi-http": {dhcpv4.WithOption(dhcpv4.OptClassIdentifier("HTTPClient:Arch:00016:UNDI:003001")), dhcpv4.WithOption(dhcpv4.OptClientArch(iana.EFI_X86_64_HTTP)), dhcpv4.WithGeneric(dhcpv4.OptionClientNetworkInterfaceIdentifier, []byte{1, 3, 1})},
	}
	for name, mods := range clients {
		pkt, err := dhcpv4.New(append(mods, dhcpv4.WithHwAddr(mac), dhcpv4.WithMessageType(dhcpv4.MessageTypeDiscover))...)
		if err != nil {
			t.Fatal(err)
		}
		d, n, err := h.readBackend(ctx, mac)
		if err != nil {
			t.Fatal(err)
		}
		r := h.updateMsg(ctx, pkt, d, n, dhcpv4.MessageTypeOffer)
		o := goldenOffer{
			YourIP: r.YourIPAddr.String(), NextServer: r.ServerIPAddr.String(), BootFile: r.BootFileName,
			Netmask: net.IP(r.SubnetMask()).String(), DNS: ips(r.DNS()), NTP: ips(r.NTPServers()), Lease: r.IPAddressLeaseTime(0).String(),
			Hostname: r.HostName(), DomainName: r.DomainName(), Broadcast: r.BroadcastAddress().String(), Router: ips(r.Router()),
			Options: map[string]string{},
		}
		codes := []int{}
		for c := range r.Options {
			codes = append(codes, int(c))
		}
		sort.Ints(codes)
		for _, c := range codes {
			o.Options[fmt.Sprintf("%03d", c)] = hex.EncodeToString(r.Options[uint8(c)])
		}
		doc.Offers[name] = o
	}

	metricsOnce.Do(metric.Init)
	ih := &script.Handler{
		Logger: logr.Discard(), Backend: goldenBackend{hw}, OSIEURL: "http://192.168.2.4:8080",
		TinkServerGRPCAddr: "192.168.2.4:42113", PublicSyslogFQDN: "192.168.2.4", IPXEScriptRetries: 3, IPXEScriptRetryDelay: 5,
		KernelName: "vmlinuz", InitrdName: "initramfs",
	}
	for _, p := range []string{"auto.ipxe"} {
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/"+goldenMAC+"/"+p, nil)
		req.RemoteAddr = "10.0.1.20:1234"
		ih.HandlerFunc()(rec, req)
		doc.Scripts[fmt.Sprintf("%s:%d", p, rec.Code)] = rec.Body.String()
	}

	return doc
}

func marshalGolden(t *testing.T, doc goldenDoc) []byte {
	t.Helper()
	b, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	return append(b, '\n')
}

func loadUpstreamHardware(t *testing.T) *v1alpha2.Hardware {
	t.Helper()
	raw, err := os.ReadFile("testdata/hardware-bmc.upstream.json")
	if err != nil {
		t.Fatal(err)
	}
	hw := &v1alpha2.Hardware{}
	if err := json.Unmarshal(raw, hw); err != nil {
		t.Fatal(err)
	}
	return hw
}

func asJSONMap(t *testing.T, b []byte) map[string]any {
	t.Helper()
	m := map[string]any{}
	if err := json.Unmarshal(b, &m); err != nil {
		t.Fatal(err)
	}
	return m
}

// TestDHCPv4OfferFromUpstreamShape serves hardware-bmc.json after migrate.Hardware (testdata/hardware-bmc.upstream.json,
// kept equal by crd/internal/migrate TestSmeeFixtureIsMigratedHardwareBMC) and compares the DHCPv4 offers, the
// DHCP and netboot data, the hardware info and the iPXE script with what the fork served for the same
// Hardware before the port (testdata/hardware-bmc.golden.json, captured at 8c090ce5).
func TestDHCPv4OfferFromUpstreamShape(t *testing.T) {
	golden, err := os.ReadFile("testdata/hardware-bmc.golden.json")
	if err != nil {
		t.Fatal(err)
	}
	got := marshalGolden(t, goldenFor(t, loadUpstreamHardware(t)))
	if diff := cmp.Diff(asJSONMap(t, golden), asJSONMap(t, got)); diff != "" {
		t.Errorf("served data differs from the pre-port golden (-golden +ported):\n%s", diff)
	}
}

// TestSmeeIgnoresPlatformFirmware pins that Smee does not read platform.firmware: it chooses the boot file from the
// client's DHCP option 93, so the firmware default of upstream (unset means UEFI), which differs from the fork's
// (a Hardware without bootMode was BIOS), changes nothing Smee serves.
func TestSmeeIgnoresPlatformFirmware(t *testing.T) {
	want := marshalGolden(t, goldenFor(t, loadUpstreamHardware(t)))
	for name, platform := range map[string]*v1alpha2.Platform{
		"BIOS":  {Arch: "amd64", Firmware: v1alpha2.FirmwareInterfaceBIOS},
		"UEFI":  {Arch: "amd64", Firmware: v1alpha2.FirmwareInterfaceUEFI},
		"unset": {Arch: "amd64"},
	} {
		t.Run(name, func(t *testing.T) {
			hw := loadUpstreamHardware(t)
			hw.Spec.Platform = platform
			if diff := cmp.Diff(asJSONMap(t, want), asJSONMap(t, marshalGolden(t, goldenFor(t, hw)))); diff != "" {
				t.Errorf("platform.firmware %s changed what Smee serves (-uefi +this):\n%s", name, diff)
			}
		})
	}
}

// TestLeaseDefaultIsUpstreams: an interface with no leaseTimeSeconds is served the 7 days upstream documents
// (the fork's CRD default was 86400 seconds, which the API server no longer fills in); a set value is served as is.
// This is a decided difference from the pre-port golden, whose Hardware set the lease explicitly.
func TestLeaseDefaultIsUpstreams(t *testing.T) {
	for name, tt := range map[string]struct {
		lease *int64
		want  string
	}{
		"unset":  {nil, "168h0m0s"},
		"1 hour": {ptrTo[int64](3600), "1h0m0s"},
		"1 day":  {ptrTo[int64](86400), "24h0m0s"},
	} {
		t.Run(name, func(t *testing.T) {
			hw := loadUpstreamHardware(t)
			ni := hw.Spec.NetworkInterfaces[goldenMAC]
			ni.DHCP = &v1alpha2.DHCP{IPv4: &v1alpha2.DHCPv4{LeaseTimeSeconds: tt.lease}}
			hw.Spec.NetworkInterfaces[goldenMAC] = ni
			doc := goldenFor(t, hw)
			for client, o := range doc.Offers {
				if o.Lease != tt.want {
					t.Errorf("%s offer lease = %s, want %s", client, o.Lease, tt.want)
				}
			}
		})
	}
}
