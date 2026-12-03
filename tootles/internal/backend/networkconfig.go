package backend

import (
	"bytes"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"slices"
	"strconv"

	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"gopkg.in/yaml.v3"
)

// defaultRouteMetricStep spaces the metrics of a family's default routes when more than one
// interface has a gateway in it: the interface the request came from gets the lowest metric.
const defaultRouteMetricStep = 100

// noCloudNetworkConfig returns the NoCloud network-config of hw:
//
//   - spec.instance.networkConfig as it is, when it is set and not empty,
//   - nil when it is set to "", which turns the network-config off,
//   - otherwise one built from the static addresses of hw's network interfaces
//     (see networkConfigFromInterfaces), or nil when none has one.
//
// nil means hw has no network-config. The NoCloud frontend then answers 404, which cloud-init and
// Talos both read as "none": Talos fails on an empty one.
//
// ip is the address the request came from, empty when hw was looked up by its lookup ID.
func noCloudNetworkConfig(hw *v1alpha2.Hardware, ip string) (*string, error) {
	if inst := hw.Spec.Instance; inst != nil && inst.NetworkConfig != nil {
		if *inst.NetworkConfig == "" {
			return nil, nil
		}
		cfg := *inst.NetworkConfig
		return &cfg, nil
	}

	cfg, err := networkConfigFromInterfaces(hw.Spec.NetworkInterfaces, ip)
	if err != nil {
		return nil, fmt.Errorf("network-config of hardware %s/%s: %w", hw.Namespace, hw.Name, err)
	}
	if cfg == nil {
		return nil, nil
	}
	var out bytes.Buffer
	enc := yaml.NewEncoder(&out)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(cfg), enc.Close()); err != nil {
		return nil, fmt.Errorf("encode network-config of hardware %s/%s: %w", hw.Namespace, hw.Name, err)
	}
	s := out.String()
	return &s, nil
}

// networkV2 is a network configuration in version 2 (netplan) format, which cloud-init and the
// Talos nocloud platform both read from a NoCloud network-config.
//
//	https://cloudinit.readthedocs.io/en/latest/reference/network-config-format-v2.html
type networkV2 struct {
	Version   int                 `yaml:"version"`
	Ethernets map[string]ethernet `yaml:"ethernets"`
	VLANs     map[string]vlan     `yaml:"vlans,omitempty"`
}

type ethernet struct {
	Match  match `yaml:"match"`
	device `yaml:",inline"`
}

type match struct {
	MACAddress quoted `yaml:"macaddress"`
}

type vlan struct {
	ID     int    `yaml:"id"`
	Link   string `yaml:"link"`
	device `yaml:",inline"`
}

// device is the address configuration of an ethernet or a VLAN.
type device struct {
	Addresses   []quoted     `yaml:"addresses,omitempty"`
	Routes      []route      `yaml:"routes,omitempty"`
	Nameservers *nameservers `yaml:"nameservers,omitempty"`
}

type route struct {
	To     quoted `yaml:"to"`
	Via    quoted `yaml:"via"`
	Metric int    `yaml:"metric,omitempty"`
}

type nameservers struct {
	Addresses []quoted `yaml:"addresses,omitempty"`
	Search    []quoted `yaml:"search,omitempty"`
}

// quoted is a string written double quoted. YAML 1.1 parsers, cloud-init's among them, read some
// plain strings as other types: digits separated by colons, each group after the first below 60,
// are a base 60 integer. QEMU's MAC address 52:54:00:12:34:56 is one, and so is an IPv6 address
// such as 2001:10:20:30:40:50:1:2.
type quoted string

// MarshalYAML implements yaml.Marshaler.
func (q quoted) MarshalYAML() (any, error) {
	return &yaml.Node{Kind: yaml.ScalarNode, Style: yaml.DoubleQuotedStyle, Value: string(q)}, nil
}

// staticLink is a network interface with at least one static address.
type staticLink struct {
	name string
	mac  string
	// vlanID is the VLAN the addresses are on, 0 for none.
	vlanID int
	device device
	// defaultRoutes are the indexes in device.Routes of the IPv4 and IPv6 default routes, -1
	// when the family has no gateway.
	defaultRoutes [2]int
	addresses     []netip.Addr
}

// networkConfigFromInterfaces builds the network configuration of the network interfaces with a
// static address (ipam.ipv4.address or ipam.ipv6.address). It returns nil when there is none.
//
// Each such interface is an ethernet matched by MAC address, with:
//
//   - its addresses, address/prefix;
//   - a default route through each family's gateway;
//   - a route for each of the family's classlessStaticRoutes;
//   - the nameservers and domainSearchList of both families as its nameservers.
//
// The ethernet is named eth<N>, N being the interface's index in MAC order. Its VLAN is that of
// ipam.ipv4.vlanID or, when that is not set, ipam.ipv6.vlanID, the one Smee boots the interface on.
// With a VLAN, the addresses, routes and nameservers go to a VLAN named eth<N>.<VLAN ID> on the
// ethernet. netplan resolves the VLAN's link through the ethernet's name, whatever the kernel
// calls the interface. Talos uses the link name as is, so the VLAN's parent exists there when
// the kernel names the interfaces eth<N> in MAC order: net.ifnames=0, which the Talos nocloud
// platform sets, with the NICs enumerated in MAC order, as the ports of one NIC are.
//
// When several interfaces have a default route in a family, their routes get the metrics 100,
// 200 and so on: lowest for the interface with the address ip, then in MAC order.
//
// Interfaces without a static address are left out, so the operating system configures them as
// it does without a network-config.
func networkConfigFromInterfaces(ifaces v1alpha2.NetworkInterfaces, ip string) (*networkV2, error) {
	want, _ := netip.ParseAddr(ip)
	var links []*staticLink
	for n, mac := range slices.Sorted(maps.Keys(ifaces)) {
		ipam := ifaces[mac].IPAM
		if ipam == nil {
			continue
		}
		link, err := newStaticLink(fmt.Sprintf("eth%d", n), string(mac), ipam)
		if err != nil {
			return nil, fmt.Errorf("network interface %s: %w", mac, err)
		}
		if link == nil {
			continue
		}
		if want.IsValid() && slices.Contains(link.addresses, want.Unmap()) {
			// The interface the request came from goes first: its default routes get the
			// lowest metrics.
			links = slices.Insert(links, 0, link)
			continue
		}
		links = append(links, link)
	}
	if len(links) == 0 {
		return nil, nil
	}

	for family := range 2 {
		var withGateway []*staticLink
		for _, link := range links {
			if link.defaultRoutes[family] >= 0 {
				withGateway = append(withGateway, link)
			}
		}
		if len(withGateway) < 2 {
			continue
		}
		for rank, link := range withGateway {
			link.device.Routes[link.defaultRoutes[family]].Metric = (rank + 1) * defaultRouteMetricStep
		}
	}

	cfg := &networkV2{Version: 2, Ethernets: map[string]ethernet{}}
	for _, link := range links {
		eth := ethernet{Match: match{MACAddress: quoted(link.mac)}}
		if link.vlanID == 0 {
			eth.device = link.device
			cfg.Ethernets[link.name] = eth
			continue
		}
		cfg.Ethernets[link.name] = eth
		if cfg.VLANs == nil {
			cfg.VLANs = map[string]vlan{}
		}
		cfg.VLANs[fmt.Sprintf("%s.%d", link.name, link.vlanID)] = vlan{ID: link.vlanID, Link: link.name, device: link.device}
	}
	return cfg, nil
}

// newStaticLink returns the configuration of the interface named name with the MAC address mac
// and the IPAM ipam, or nil when ipam has no static address.
func newStaticLink(name, mac string, ipam *v1alpha2.IPAM) (*staticLink, error) {
	link := &staticLink{name: name, mac: mac, defaultRoutes: [2]int{-1, -1}}
	var (
		staticRoutes []route
		dns          []quoted
		search       []quoted
	)
	for family, cfg := range []*v1alpha2.IP{ipam.IPv4, ipam.IPv6} {
		if cfg == nil || cfg.Address == "" {
			continue
		}
		field := [2]string{"ipv4", "ipv6"}[family]
		addr, err := parseFamilyAddr(cfg.Address, family)
		if err != nil {
			return nil, fmt.Errorf("ipam.%s.address: %w", field, err)
		}
		bits, err := strconv.Atoi(cfg.Prefix)
		if err != nil || bits < 0 || bits > addr.BitLen() {
			return nil, fmt.Errorf("ipam.%s.prefix %q is not a prefix length for %s", field, cfg.Prefix, addr)
		}
		link.addresses = append(link.addresses, addr)
		link.device.Addresses = append(link.device.Addresses, quoted(netip.PrefixFrom(addr, bits).String()))

		if cfg.Gateway != "" {
			gw, err := parseFamilyAddr(cfg.Gateway, family)
			if err != nil {
				return nil, fmt.Errorf("ipam.%s.gateway: %w", field, err)
			}
			link.defaultRoutes[family] = len(link.device.Routes)
			to := [2]string{"0.0.0.0/0", "::/0"}[family]
			link.device.Routes = append(link.device.Routes, route{To: quoted(to), Via: quoted(gw.String())})
		}
		for _, r := range cfg.ClasslessStaticRoutes {
			to, err := netip.ParsePrefix(r.DestinationDescriptor)
			if err != nil {
				return nil, fmt.Errorf("ipam.%s.classlessStaticRoutes destination %q: %w", field, r.DestinationDescriptor, err)
			}
			via, err := netip.ParseAddr(r.Router)
			if err != nil {
				return nil, fmt.Errorf("ipam.%s.classlessStaticRoutes router %q: %w", field, r.Router, err)
			}
			staticRoutes = append(staticRoutes, route{To: quoted(to.String()), Via: quoted(via.String())})
		}
		for _, ns := range cfg.Nameservers {
			addr, err := netip.ParseAddr(string(ns))
			if err != nil {
				return nil, fmt.Errorf("ipam.%s.nameservers: %w", field, err)
			}
			dns = appendNew(dns, quoted(addr.String()))
		}
		for _, domain := range cfg.DomainSearchList {
			search = appendNew(search, quoted(domain))
		}
	}
	if len(link.addresses) == 0 {
		return nil, nil
	}
	// The default routes come first, so their indexes stay valid.
	link.device.Routes = append(link.device.Routes, staticRoutes...)
	if len(dns) > 0 || len(search) > 0 {
		link.device.Nameservers = &nameservers{Addresses: dns, Search: search}
	}

	vlanID, err := interfaceVLAN(ipam)
	if err != nil {
		return nil, err
	}
	link.vlanID = vlanID
	return link, nil
}

// interfaceVLAN returns the VLAN of an interface: that of ipam.ipv4.vlanID or, when it is not set,
// of ipam.ipv6.vlanID, as Smee uses it. It returns 0 for none: no vlanID, or VLAN 0, which is
// untagged.
func interfaceVLAN(ipam *v1alpha2.IPAM) (int, error) {
	field, value := "", ""
	for family, cfg := range []*v1alpha2.IP{ipam.IPv4, ipam.IPv6} {
		if cfg != nil && cfg.VLANID != nil && *cfg.VLANID != "" {
			field, value = [2]string{"ipv4", "ipv6"}[family], *cfg.VLANID
			break
		}
	}
	if value == "" {
		return 0, nil
	}
	id, err := strconv.Atoi(value)
	// 4095 is reserved; Linux refuses it.
	if err != nil || id < 0 || id > 4094 {
		return 0, fmt.Errorf("ipam.%s.vlanID %q is not a VLAN ID the interface can be on", field, value)
	}
	return id, nil
}

// parseFamilyAddr parses s as an address of family, 0 for IPv4 and 1 for IPv6.
func parseFamilyAddr(s string, family int) (netip.Addr, error) {
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Addr{}, err
	}
	addr = addr.Unmap()
	if addr.Is4() != (family == 0) {
		return netip.Addr{}, errors.New(s + " is not an " + [2]string{"IPv4", "IPv6"}[family] + " address")
	}
	return addr, nil
}

// appendNew appends v to s unless s has it.
func appendNew[T comparable](s []T, v T) []T {
	if slices.Contains(s, v) {
		return s
	}
	return append(s, v)
}
