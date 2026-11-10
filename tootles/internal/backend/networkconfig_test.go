package backend

import (
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"gopkg.in/yaml.v3"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// hardwareWith returns a Hardware with the network interfaces ifaces.
func hardwareWith(ifaces v1alpha2.NetworkInterfaces) *v1alpha2.Hardware {
	return &v1alpha2.Hardware{
		ObjectMeta: metav1.ObjectMeta{Name: "hw", Namespace: "tink"},
		Spec:       v1alpha2.HardwareSpec{NetworkInterfaces: ifaces},
	}
}

func static(ipv4, ipv6 *v1alpha2.IP) v1alpha2.NetworkInterface {
	return v1alpha2.NetworkInterface{IPAM: &v1alpha2.IPAM{IPv4: ipv4, IPv6: ipv6}}
}

// liveInterface is shaped like the IPAM CAPT writes to a Hardware.
func liveInterface() *v1alpha2.IP {
	return &v1alpha2.IP{
		Address:               "10.1.40.37",
		Prefix:                "16",
		Gateway:               "10.1.0.1",
		Hostname:              ptr("talos-9c-6b-00-70-59-8a"),
		Nameservers:           []v1alpha2.Nameserver{"10.1.0.1", "1.1.1.1"},
		ClasslessStaticRoutes: []v1alpha2.ClasslessStaticRoute{{DestinationDescriptor: "10.1.1.100/32", Router: "10.1.0.1"}},
	}
}

// decoded decodes a network-config into plain values for comparison.
func decoded(t *testing.T, cfg string) map[string]any {
	t.Helper()
	got := map[string]any{}
	if err := yaml.Unmarshal([]byte(cfg), &got); err != nil {
		t.Fatalf("network-config %q: %v", cfg, err)
	}
	return got
}

// eth returns an ethernet matched by mac with the device fields of dev.
func eth(mac string, dev map[string]any) map[string]any {
	e := map[string]any{"match": map[string]any{"macaddress": mac}}
	for k, v := range dev {
		e[k] = v
	}
	return e
}

func defaultRoute(to, via string, metric int) map[string]any {
	r := map[string]any{"to": to, "via": via}
	if metric != 0 {
		r["metric"] = metric
	}
	return r
}

func TestNoCloudNetworkConfig(t *testing.T) {
	dualStack := static(
		&v1alpha2.IP{
			Address: "10.0.0.5", Prefix: "24", Gateway: "10.0.0.1",
			Nameservers:      []v1alpha2.Nameserver{"10.0.0.53", "2001:db8::53"},
			DomainSearchList: []string{"example.com", "tinkerbell.org"},
		},
		&v1alpha2.IP{
			Address: "2001:db8::5", Prefix: "64", Gateway: "fe80::1",
			Nameservers:           []v1alpha2.Nameserver{"2001:db8::53"},
			DomainSearchList:      []string{"example.com"},
			ClasslessStaticRoutes: []v1alpha2.ClasslessStaticRoute{{DestinationDescriptor: "2001:db8:2::/64", Router: "2001:db8::2"}},
		},
	)
	withVLAN := func(ipv4, ipv6 *string) v1alpha2.NetworkInterface {
		iface := static(&v1alpha2.IP{Address: "10.0.0.5", Prefix: "24", Gateway: "10.0.0.1", VLANID: ipv4}, nil)
		if ipv6 != nil {
			iface.IPAM.IPv6 = &v1alpha2.IP{Address: "2001:db8::5", Prefix: "64", VLANID: ipv6}
		}
		return iface
	}
	twoGateways := v1alpha2.NetworkInterfaces{
		"02:00:00:00:00:01": static(&v1alpha2.IP{Address: "10.0.0.5", Prefix: "24", Gateway: "10.0.0.1"}, nil),
		"02:00:00:00:00:02": static(&v1alpha2.IP{Address: "10.0.1.5", Prefix: "24", Gateway: "10.0.1.1"}, nil),
	}
	twoGatewaysWant := func(first, second int) map[string]any {
		return map[string]any{"version": 2, "ethernets": map[string]any{
			"eth0": eth("02:00:00:00:00:01", map[string]any{
				"addresses": []any{"10.0.0.5/24"},
				"routes":    []any{defaultRoute("0.0.0.0/0", "10.0.0.1", first)},
			}),
			"eth1": eth("02:00:00:00:00:02", map[string]any{
				"addresses": []any{"10.0.1.5/24"},
				"routes":    []any{defaultRoute("0.0.0.0/0", "10.0.1.1", second)},
			}),
		}}
	}

	tests := map[string]struct {
		hw *v1alpha2.Hardware
		ip string
		// want is the decoded network-config, nil for none.
		want map[string]any
	}{
		"no network interfaces": {hw: hardwareWith(nil)},
		"no static address": {hw: hardwareWith(v1alpha2.NetworkInterfaces{
			"02:00:00:00:00:01": {DHCP: &v1alpha2.DHCP{IPv4: &v1alpha2.DHCPv4{}}},
			"02:00:00:00:00:02": static(&v1alpha2.IP{Hostname: ptr("only-a-hostname"), VLANID: ptr("110")}, nil),
		})},
		"the address CAPT claims": {
			hw: hardwareWith(v1alpha2.NetworkInterfaces{"9c:6b:00:70:59:8a": static(liveInterface(), nil)}),
			ip: "10.1.40.37",
			want: map[string]any{"version": 2, "ethernets": map[string]any{
				"eth0": eth("9c:6b:00:70:59:8a", map[string]any{
					"addresses":   []any{"10.1.40.37/16"},
					"routes":      []any{defaultRoute("0.0.0.0/0", "10.1.0.1", 0), defaultRoute("10.1.1.100/32", "10.1.0.1", 0)},
					"nameservers": map[string]any{"addresses": []any{"10.1.0.1", "1.1.1.1"}},
				}),
			}},
		},
		"dual stack": {
			hw: hardwareWith(v1alpha2.NetworkInterfaces{"02:00:00:00:00:01": dualStack}),
			want: map[string]any{"version": 2, "ethernets": map[string]any{
				"eth0": eth("02:00:00:00:00:01", map[string]any{
					"addresses": []any{"10.0.0.5/24", "2001:db8::5/64"},
					"routes": []any{
						defaultRoute("0.0.0.0/0", "10.0.0.1", 0),
						defaultRoute("::/0", "fe80::1", 0),
						defaultRoute("2001:db8:2::/64", "2001:db8::2", 0),
					},
					"nameservers": map[string]any{
						"addresses": []any{"10.0.0.53", "2001:db8::53"},
						"search":    []any{"example.com", "tinkerbell.org"},
					},
				}),
			}},
		},
		"VLAN": {
			hw: hardwareWith(v1alpha2.NetworkInterfaces{"02:00:00:00:00:01": withVLAN(ptr("110"), nil)}),
			want: map[string]any{
				"version":   2,
				"ethernets": map[string]any{"eth0": eth("02:00:00:00:00:01", nil)},
				"vlans": map[string]any{"eth0.110": map[string]any{
					"id": 110, "link": "eth0",
					"addresses": []any{"10.0.0.5/24"},
					"routes":    []any{defaultRoute("0.0.0.0/0", "10.0.0.1", 0)},
				}},
			},
		},
		"VLAN of IPv6 when IPv4 has none": {
			hw: hardwareWith(v1alpha2.NetworkInterfaces{"02:00:00:00:00:01": withVLAN(nil, ptr("120"))}),
			want: map[string]any{
				"version":   2,
				"ethernets": map[string]any{"eth0": eth("02:00:00:00:00:01", nil)},
				"vlans": map[string]any{"eth0.120": map[string]any{
					"id": 120, "link": "eth0",
					"addresses": []any{"10.0.0.5/24", "2001:db8::5/64"},
					"routes":    []any{defaultRoute("0.0.0.0/0", "10.0.0.1", 0)},
				}},
			},
		},
		"VLAN 0 is untagged": {
			hw: hardwareWith(v1alpha2.NetworkInterfaces{"02:00:00:00:00:01": withVLAN(ptr("0"), nil)}),
			want: map[string]any{"version": 2, "ethernets": map[string]any{
				"eth0": eth("02:00:00:00:00:01", map[string]any{
					"addresses": []any{"10.0.0.5/24"},
					"routes":    []any{defaultRoute("0.0.0.0/0", "10.0.0.1", 0)},
				}),
			}},
		},
		"two gateways, request from the second interface": {
			hw: hardwareWith(twoGateways), ip: "10.0.1.5", want: twoGatewaysWant(200, 100),
		},
		"two gateways, looked up by lookup ID": {
			hw: hardwareWith(twoGateways), want: twoGatewaysWant(100, 200),
		},
		"names count interfaces without a static address": {
			hw: hardwareWith(v1alpha2.NetworkInterfaces{
				"02:00:00:00:00:01": {DHCP: &v1alpha2.DHCP{IPv4: &v1alpha2.DHCPv4{}}},
				"02:00:00:00:00:02": static(&v1alpha2.IP{Address: "10.0.0.5", Prefix: "24"}, nil),
			}),
			want: map[string]any{"version": 2, "ethernets": map[string]any{
				"eth1": eth("02:00:00:00:00:02", map[string]any{"addresses": []any{"10.0.0.5/24"}}),
			}},
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := noCloudNetworkConfig(tt.hw, tt.ip)
			if err != nil {
				t.Fatal(err)
			}
			if tt.want == nil {
				if got != nil {
					t.Fatalf("got network-config %q, want none", *got)
				}
				return
			}
			if got == nil {
				t.Fatal("got no network-config")
			}
			if diff := cmp.Diff(tt.want, decoded(t, *got)); diff != "" {
				t.Fatalf("(-want +got):\n%s", diff)
			}
		})
	}
}

func TestNoCloudNetworkConfigFromInstance(t *testing.T) {
	hw := hardwareWith(v1alpha2.NetworkInterfaces{"9c:6b:00:70:59:8a": static(liveInterface(), nil)})
	hw.Spec.Instance = &v1alpha2.Instance{NetworkConfig: ptr("network:\n  version: 2\n")}
	got, err := noCloudNetworkConfig(hw, "10.1.40.37")
	if err != nil || got == nil || *got != "network:\n  version: 2\n" {
		t.Fatalf("got %v, %v; want spec.instance.networkConfig as it is", got, err)
	}

	hw.Spec.Instance.NetworkConfig = ptr("")
	if got, err := noCloudNetworkConfig(hw, "10.1.40.37"); err != nil || got != nil {
		t.Fatalf("got %v, %v; want none when spec.instance.networkConfig is empty", got, err)
	}
}

// TestNoCloudNetworkConfigFormat checks the text cloud-init and Talos parse: every string is
// double quoted, so a YAML 1.1 parser does not read QEMU's MAC address 52:54:00:12:34:56 as a
// base 60 integer, as PyYAML does when it is plain.
func TestNoCloudNetworkConfigFormat(t *testing.T) {
	iface := liveInterface()
	iface.DomainSearchList = []string{"example.com"}
	hw := hardwareWith(v1alpha2.NetworkInterfaces{"52:54:00:12:34:56": static(iface, nil)})
	got, err := noCloudNetworkConfig(hw, "")
	if err != nil {
		t.Fatal(err)
	}
	want := `version: 2
ethernets:
  eth0:
    match:
      macaddress: "52:54:00:12:34:56"
    addresses:
      - "10.1.40.37/16"
    routes:
      - to: "0.0.0.0/0"
        via: "10.1.0.1"
      - to: "10.1.1.100/32"
        via: "10.1.0.1"
    nameservers:
      addresses:
        - "10.1.0.1"
        - "1.1.1.1"
      search:
        - "example.com"
`
	if diff := cmp.Diff(want, *got); diff != "" {
		t.Fatalf("(-want +got):\n%s", diff)
	}
}

func TestNoCloudNetworkConfigErrors(t *testing.T) {
	tests := map[string]struct {
		ipv4    *v1alpha2.IP
		ipv6    *v1alpha2.IP
		wantErr string
	}{
		"no prefix":                 {ipv4: &v1alpha2.IP{Address: "10.0.0.5"}, wantErr: "ipam.ipv4.prefix"},
		"prefix too long":           {ipv4: &v1alpha2.IP{Address: "10.0.0.5", Prefix: "33"}, wantErr: "ipam.ipv4.prefix"},
		"not an address":            {ipv4: &v1alpha2.IP{Address: "host.example.com", Prefix: "24"}, wantErr: "ipam.ipv4.address"},
		"IPv6 address in ipv4":      {ipv4: &v1alpha2.IP{Address: "2001:db8::5", Prefix: "64"}, wantErr: "ipam.ipv4.address"},
		"IPv4 gateway in ipv6":      {ipv6: &v1alpha2.IP{Address: "2001:db8::5", Prefix: "64", Gateway: "10.0.0.1"}, wantErr: "ipam.ipv6.gateway"},
		"route without a prefix":    {ipv4: &v1alpha2.IP{Address: "10.0.0.5", Prefix: "24", ClasslessStaticRoutes: []v1alpha2.ClasslessStaticRoute{{DestinationDescriptor: "10.1.0.0", Router: "10.0.0.1"}}}, wantErr: "classlessStaticRoutes destination"},
		"nameserver not an address": {ipv4: &v1alpha2.IP{Address: "10.0.0.5", Prefix: "24", Nameservers: []v1alpha2.Nameserver{"dns.example.com"}}, wantErr: "ipam.ipv4.nameservers"},
		"several VLANs":             {ipv4: &v1alpha2.IP{Address: "10.0.0.5", Prefix: "24", VLANID: ptr("110,120")}, wantErr: "ipam.ipv4.vlanID"},
		"reserved VLAN":             {ipv4: &v1alpha2.IP{Address: "10.0.0.5", Prefix: "24", VLANID: ptr("4095")}, wantErr: "ipam.ipv4.vlanID"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			hw := hardwareWith(v1alpha2.NetworkInterfaces{"02:00:00:00:00:01": static(tt.ipv4, tt.ipv6)})
			got, err := noCloudNetworkConfig(hw, "")
			if err == nil || !strings.Contains(err.Error(), tt.wantErr) {
				t.Fatalf("got %v, error %v; want an error about %s", got, err, tt.wantErr)
			}
			if !strings.Contains(err.Error(), "tink/hw") || !strings.Contains(err.Error(), "02:00:00:00:00:01") {
				t.Errorf("error %q does not name the Hardware and the interface", err)
			}
		})
	}
}
