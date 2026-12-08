package migrate

import (
	"fmt"
	"maps"
	"net/netip"
	"net/url"
	"regexp"
	"slices"
	"strconv"
	"strings"

	"github.com/tinkerbell/tinkerbell/api/conversion"
	v1alpha2 "github.com/tinkerbell/tinkerbell/api/v1alpha2/tinkerbell"
	"github.com/tinkerbell/tinkerbell/crd/internal/legacy"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var (
	hostnameRE  = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)
	rpiSerialRE = regexp.MustCompile(`^([0-9a-f]{8}|[0-9a-f]{16})$`)
	refKeyRE    = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
)

func typeMeta(kind string) metav1.TypeMeta {
	return metav1.TypeMeta{APIVersion: v1alpha2.GroupVersion.String(), Kind: kind}
}

// Hardware converts a Hardware stored in the fork's earlier v1alpha2 shape (HW 3.1). Values that have no
// valid place in upstream's shape are left out and reported.
func Hardware(in *legacy.Hardware) (*v1alpha2.Hardware, []Lossy, error) {
	var l lossy
	out := &v1alpha2.Hardware{TypeMeta: typeMeta("Hardware"), ObjectMeta: *in.DeepCopy()}
	ns := in.Namespace
	s := in.Spec

	if s.AgentID != "" {
		out.Spec.Agent = &v1alpha2.Agent{ID: s.AgentID}
	}
	if s.Auto.EnrollmentEnabled {
		out.Spec.Workflows = &v1alpha2.HardwareWorkflows{EnrollmentEnabled: ptr(true)}
	}

	platform := v1alpha2.Platform{}
	switch arch := strings.ToLower(s.Arch); arch {
	case "x86_64", "amd64", "aarch64", "arm64":
		platform.Arch = arch
	case "", "x86", "i386", "i686":
		// The x86_64 default.
	default:
		l.addf("spec.arch", "arch %q is not one upstream knows and is left out", s.Arch)
	}
	if b := s.BMC; b != nil {
		switch strings.ToUpper(string(b.BootMode)) {
		case "":
		case "UEFI":
			platform.Firmware = v1alpha2.FirmwareInterfaceUEFI
		case "BIOS":
			if platform.Arch == "aarch64" || platform.Arch == "arm64" {
				l.addf("spec.bmc.bootMode", "firmware BIOS is not valid with arch %s and is left out", platform.Arch)
			} else {
				platform.Firmware = v1alpha2.FirmwareInterfaceBIOS
			}
		default:
			l.addf("spec.bmc.bootMode", "bootMode %q is neither UEFI nor BIOS and is left out", b.BootMode)
		}
	}
	if platform != (v1alpha2.Platform{}) {
		out.Spec.Platform = &platform
	}

	keys := sshKeys(s.Instance, &l)
	if err := hardwareBMC(in, out, &l); err != nil {
		return nil, nil, err
	}
	instance(s.Instance, out, keys, &l)

	for key, ref := range s.References {
		path := "spec.references." + key
		switch {
		case !refKeyRE.MatchString(key):
			l.addf(path, "the key is not a valid identifier (%s) and the reference is left out", refKeyRE)
		case ref.Namespace != "" && ref.Namespace != ns:
			l.addf(path+".namespace", "the reference names %s/%s in another namespace, which upstream cannot", ref.Namespace, ref.Name)
		default:
			if out.Spec.References == nil {
				out.Spec.References = map[string]v1alpha2.Reference{}
			}
			out.Spec.References[key] = v1alpha2.Reference{Group: ref.Group, Name: ref.Name, Resource: ref.Resource, Version: ref.Version}
		}
	}
	seen := map[string]bool{}
	for _, d := range s.StorageDevices {
		name := d.Name
		if name == "" {
			continue
		}
		if !strings.HasPrefix(name, "/dev/") {
			name = "/dev/" + name
		}
		if !seen[name] {
			seen[name] = true
			out.Spec.StorageDevices = append(out.Spec.StorageDevices, v1alpha2.StorageDevice{Name: name})
		}
	}
	for mac, ni := range s.NetworkInterfaces {
		if out.Spec.NetworkInterfaces == nil {
			out.Spec.NetworkInterfaces = v1alpha2.NetworkInterfaces{}
		}
		out.Spec.NetworkInterfaces[v1alpha2.MAC(mac)] = networkInterface(string(mac), ni, &l)
	}

	if a := in.Status.Attributes; a != nil {
		out.Status.Attributes = &v1alpha2.HardwareAttributes{}
		if err := jsonCopy(a, out.Status.Attributes); err != nil {
			return nil, nil, fmt.Errorf("status.attributes: %w", err)
		}
	}
	// The conditions are Rufio's to recompute, and have another vocabulary upstream.

	if err := migrateStash(out, conversion.StashHashes{OldSpec: in.Spec, NewSpec: out.Spec}); err != nil {
		return nil, nil, err
	}
	return out, l, nil
}

// migrateStash rewrites the conversion stash the object carries, and drops the other version's stash, which
// a stored object does not keep.
func migrateStash(obj metav1.Object, h conversion.StashHashes) error {
	if _, err := conversion.MigrateStash(obj, conversion.AnnotationV1Alpha1, h); err != nil {
		return err
	}
	if ann := obj.GetAnnotations(); ann != nil {
		if _, ok := ann[conversion.AnnotationV1Alpha2]; ok {
			delete(ann, conversion.AnnotationV1Alpha2)
			if len(ann) == 0 {
				ann = nil
			}
			obj.SetAnnotations(ann)
		}
	}
	return nil
}

// sshKeys returns the valid, distinct SSH keys of an instance, at most 32.
func sshKeys(in *legacy.Instance, l *lossy) []string {
	if in == nil {
		return nil
	}
	var keys []string
	for i, k := range in.SSHKeys {
		switch {
		case k == "" || len(k) > 16384:
			l.addf(fmt.Sprintf("spec.instance.sshKeys[%d]", i), "a key must be 1 to 16384 characters")
		case slices.Contains(keys, k):
		case len(keys) == 32:
			l.addf(fmt.Sprintf("spec.instance.sshKeys[%d]", i), "at most 32 keys are kept")
		default:
			keys = append(keys, k)
		}
	}
	return keys
}

func hardwareBMC(in *legacy.Hardware, out *v1alpha2.Hardware, l *lossy) error {
	b := in.Spec.BMC
	if b == nil || b.Connection == nil {
		return nil
	}
	conn, err := connection(b.Connection, in.Namespace, "spec.bmc.connection", l)
	if err != nil {
		return err
	}
	out.Spec.BMC = &v1alpha2.HardwareBMC{Connection: *conn}
	// serialConsole stays unset: Secondstar falls back to instance.sshKeys (D2), so the console keeps taking
	// those keys, and a copy would freeze them: removing a key from instance.sshKeys would not revoke it.
	return nil
}

// rewriteHardwareText rewrites the template paths in text of a Hardware. Rendering is opt-in on a Hardware, so text
// that is not a Go template (cloud-init Jinja, say) was never rendered as one: it passes unchanged, with no report.
func rewriteHardwareText(text string) (string, []Lossy) {
	if !IsTemplate(text) {
		return text, nil
	}
	out, lost, _ := RewriteTemplatePaths(text)
	return out, lost
}

func instance(in *legacy.Instance, out *v1alpha2.Hardware, keys []string, l *lossy) {
	if in == nil {
		return
	}
	text := func(field string, v *string) *string {
		if v == nil {
			return nil
		}
		s, lost := rewriteHardwareText(*v)
		for _, x := range lost {
			l.addf("spec.instance."+field, "template path %s %s", x.Path, x.Reason)
		}
		return &s
	}
	inst := v1alpha2.Instance{
		LookupID:      in.LookupID,
		MetaData:      text("metadata", in.Metadata),
		NetworkConfig: text("networkConfig", in.NetworkConfig),
		UserData:      text("userdata", in.Userdata),
		VendorData:    text("vendordata", in.Vendordata),
		SSHKeys:       keys,
	}
	if inst.LookupID != "" || inst.MetaData != nil || inst.NetworkConfig != nil || inst.UserData != nil || inst.VendorData != nil || len(inst.SSHKeys) > 0 {
		out.Spec.Instance = &inst
	}
	if len(in.Vars) > 0 {
		out.Spec.Vars = maps.Clone(in.Vars)
	}
	if o := in.OSIE; o != nil {
		osie := v1alpha2.OSIE{KernelParams: slices.Clone(o.KernelParams)}
		for _, u := range []struct {
			field string
			src   string
			dst   *string
		}{{"initrdURL", o.InitrdURL, &osie.InitrdURL}, {"isoURL", o.ISOURL, &osie.ISOURL}, {"kernelURL", o.KernelURL, &osie.KernelURL}} {
			switch {
			case u.src == "":
			case httpURL(u.src):
				*u.dst = u.src
			default:
				l.addf("spec.instance.osie."+u.field, "%q is not an absolute http or https URL and is left out", u.src)
			}
		}
		for i, f := range o.Files {
			contents, lost := rewriteHardwareText(f.Contents)
			for _, x := range lost {
				l.addf(fmt.Sprintf("spec.instance.osie.files[%d].contents", i), "template path %s %s", x.Path, x.Reason)
			}
			osie.Files = append(osie.Files, v1alpha2.OSIEFile{Path: f.Path, Contents: contents, Mode: f.Mode})
		}
		out.Spec.OSIE = &osie
	}
}

func httpURL(s string) bool {
	u, err := url.Parse(s)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != ""
}

func networkInterface(mac string, in legacy.NetworkInterface, l *lossy) v1alpha2.NetworkInterface {
	path := "spec.networkInterfaces." + mac
	var out v1alpha2.NetworkInterface
	if d := in.DHCP; d != nil {
		out.DHCP = &v1alpha2.DHCP{}
		if v := d.IPv4; v != nil {
			out.DHCP.IPv4 = &v1alpha2.DHCPv4{LeaseTimeSeconds: v.LeaseTimeSeconds}
			if v.Disabled {
				out.DHCP.IPv4.Disabled = ptr(true)
			}
		}
		if v := d.IPv6; v != nil {
			out.DHCP.IPv6 = dhcpv6(v, path+".dhcp.ipv6", l)
		}
	}
	if in.IPAM != nil {
		out.IPAM = ipam(in.IPAM, path+".ipam", l)
	}
	if in.Netboot != nil {
		out.Netboot = netboot(in.Netboot, path+".netboot", l)
	}
	return out
}

func dhcpv6(v *legacy.DHCPv6, path string, l *lossy) *v1alpha2.DHCPv6 {
	out := &v1alpha2.DHCPv6{ValidLifetimeSeconds: v.ValidLifetime, PreferredLifetimeSeconds: v.PreferredLifetime, InformationRefreshTimeSeconds: v.InformationRefreshTime}
	if v.Disabled {
		out.Disabled = ptr(true)
	}
	if t := out.InformationRefreshTimeSeconds; t != nil && *t < 600 {
		l.addf(path+".informationRefreshTime", "%d is below the minimum of 600 seconds and is raised to it", *t)
		out.InformationRefreshTimeSeconds = ptr(int64(600))
	}
	valid := int64(604800)
	if t := out.ValidLifetimeSeconds; t != nil {
		valid = *t
	}
	if t := out.PreferredLifetimeSeconds; t != nil && *t > valid {
		l.addf(path+".preferredLifetime", "%d exceeds the valid lifetime and is lowered to it (%d)", *t, valid)
		out.PreferredLifetimeSeconds = ptr(valid)
	}
	return out
}

func tftpOrHTTP(u string) bool {
	scheme, _, ok := strings.Cut(u, "://")
	return ok && slices.Contains([]string{"tftp", "http", "https"}, scheme)
}

func ipxe(v *legacy.IPXE, path string, l *lossy) *v1alpha2.IPXE {
	n := &v1alpha2.IPXE{Binary: v.Binary}
	if v.Script != "" {
		if strings.HasPrefix(v.Script, "#!ipxe") {
			n.Script = v.Script
		} else {
			l.addf(path+".script", "the script does not start with #!ipxe and is left out")
		}
	}
	if v.URL != "" {
		if tftpOrHTTP(v.URL) {
			n.URL = v.URL
		} else {
			l.addf(path+".url", "%q is not a tftp, http or https URL and is left out", v.URL)
		}
	}
	if n.Script != "" && n.URL != "" {
		l.addf(path, "script and url are mutually exclusive; the url is left out")
		n.URL = ""
	}
	return n
}

func netboot(in *legacy.Netboot, path string, l *lossy) *v1alpha2.Netboot {
	out := &v1alpha2.Netboot{}
	if in.Disabled {
		out.Disabled = ptr(true)
	}
	if v := in.IPv4; v != nil {
		if (v.BootFileName == "") != (v.TFTPServerName == "") {
			l.addf(path+".ipv4", "bootFileName and tftpServerName must be set together; both are left out")
		} else {
			out.IPv4 = &v1alpha2.Netbootv4{BootFileName: v.BootFileName, TFTPServerName: v.TFTPServerName}
		}
	}
	if v := in.IPv6; v != nil {
		n := &v1alpha2.Netbootv6{BootFileParams: slices.Clone(v.BootFileParams)}
		if v.BootFileURL != "" {
			if tftpOrHTTP(v.BootFileURL) {
				n.BootFileURL = v.BootFileURL
			} else {
				l.addf(path+".ipv6.bootFileURL", "%q is not a tftp, http or https URL and is left out", v.BootFileURL)
			}
		}
		out.IPv6 = n
	}
	if v := in.IPXE; v != nil {
		out.IPXE = ipxe(v, path+".ipxe", l)
	}
	if v := in.PXELINUX; v != nil {
		out.PXELINUX = &v1alpha2.PXELINUX{Config: v.Config}
	}
	if v := in.RPI; v != nil {
		serial := strings.ToLower(v.SerialNum)
		if rpiSerialRE.MatchString(serial) {
			out.RPI = &v1alpha2.RPI{ConfigTxt: v.ConfigTxt, FirmwarePath: v.FirmwarePath, SerialNumber: serial}
		} else {
			l.addf(path+".rpi.serialNum", "%q is not 8 or 16 hex digits and the rpi settings are left out", v.SerialNum)
		}
	}
	return out
}

// subnets collects the two families' configurations of one interface.
type subnets struct{ v4, v6 *v1alpha2.IPConfig }

// of returns the configuration of the family of a, which it creates.
func (s *subnets) of(a netip.Addr) *v1alpha2.IPConfig {
	p := &s.v6
	if a.Is4() {
		p = &s.v4
	}
	if *p == nil {
		*p = &v1alpha2.IPConfig{}
	}
	return *p
}

// ipam moves the per-family addressing of the fork's shape to upstream's: the hostname and VLAN are shared by
// both families, the prefix is a number, and every address must be of its family.
func ipam(in *legacy.IPAM, path string, l *lossy) *v1alpha2.IPAM {
	out := &v1alpha2.IPAM{}
	var s subnets
	for _, fam := range []struct {
		name string
		ip   *legacy.IP
	}{{"ipv4", in.IPv4}, {"ipv6", in.IPv6}} {
		if fam.ip == nil {
			continue
		}
		p := path + "." + fam.name
		hostnameAndVLAN(fam.ip, out, p, l)
		ipAddress(fam.ip, &s, p, l)
		ipLists(fam.ip, &s, p, l)
		if len(fam.ip.DomainSearchList) > 0 {
			// A search list names no address, so it stays with the family it was written under.
			zero := netip.IPv4Unspecified()
			if fam.name == "ipv6" {
				zero = netip.IPv6Unspecified()
			}
			c := s.of(zero)
			c.DomainSearchList = append(c.DomainSearchList, fam.ip.DomainSearchList...)
		}
	}
	out.IPv4, out.IPv6 = s.v4, s.v6
	return out
}

func hostnameAndVLAN(ip *legacy.IP, out *v1alpha2.IPAM, p string, l *lossy) {
	if h := ip.Hostname; h != nil && *h != "" {
		switch {
		case !hostnameRE.MatchString(*h) || len(*h) > 253:
			l.addf(p+".hostname", "%q is not a valid host name and is left out", *h)
		case out.Hostname == nil:
			out.Hostname = ptr(*h)
		case *out.Hostname != *h:
			l.addf(p+".hostname", "upstream keeps one host name for both families; %q is left out", *h)
		}
	}
	if ip.VLANID == nil || *ip.VLANID == "" {
		return
	}
	ids := strings.Split(*ip.VLANID, ",")
	for _, extra := range ids[1:] {
		l.addf(p+".vlanID", "upstream has one VLAN per interface; %q is left out", strings.TrimSpace(extra))
	}
	n, err := strconv.ParseInt(strings.TrimSpace(ids[0]), 10, 32)
	switch {
	case err != nil || n < 1 || n > 4094:
		l.addf(p+".vlanID", "%q is not a VLAN ID from 1 to 4094 and is left out", ids[0])
	case out.VLANID == nil:
		out.VLANID = ptr(int32(n))
	case int64(*out.VLANID) != n:
		l.addf(p+".vlanID", "upstream has one VLAN per interface; %d is left out", n)
	}
}

// ipAddress places the address, the prefix and the gateway, which are one subnet.
func ipAddress(ip *legacy.IP, s *subnets, p string, l *lossy) {
	var prefix int
	if ip.Prefix != "" {
		n, err := strconv.Atoi(ip.Prefix)
		if err != nil {
			l.addf(p+".prefix", "%q is not a prefix length and is left out", ip.Prefix)
		}
		prefix = n
	}
	if ip.Address == "" {
		if ip.Gateway != "" {
			l.addf(p+".gateway", "a gateway without an address is left out")
		}
		return
	}
	addr, err := netip.ParseAddr(ip.Address)
	switch {
	case err != nil:
		l.addf(p+".address", "%q is not an IP address and is left out", ip.Address)
		return
	case prefix < 1 || prefix > addr.BitLen():
		l.addf(p+".address", "%s has no usable prefix length (%q), so it is left out", ip.Address, ip.Prefix)
		return
	}
	c := s.of(addr)
	c.Address, c.Prefix = addr.String(), int32(prefix)
	gw := ip.Gateway
	if gw == "" {
		return
	}
	g, err := netip.ParseAddr(gw)
	subnet := netip.PrefixFrom(addr, prefix).Masked()
	switch {
	case err != nil || g.Is4() != addr.Is4():
		l.addf(p+".gateway", "%q is not an IP address of the family of the address and is left out", gw)
	case !subnet.Contains(g) && (g.Is4() || !g.IsLinkLocalUnicast()):
		l.addf(p+".gateway", "%s is not in the subnet %s and is left out", gw, subnet)
	default:
		c.Gateway = g.String()
	}
}

// ipLists places the name servers, time servers and routes in the family they are addresses of.
func ipLists(ip *legacy.IP, s *subnets, p string, l *lossy) {
	for i, n := range ip.Nameservers {
		if a, err := netip.ParseAddr(string(n)); err == nil {
			c := s.of(a)
			c.Nameservers = append(c.Nameservers, v1alpha2.Nameserver(a.String()))
		} else {
			l.addf(fmt.Sprintf("%s.nameservers[%d]", p, i), "%q is not an IP address and is left out", n)
		}
	}
	for i, n := range ip.NTPServers {
		if a, err := netip.ParseAddr(string(n)); err == nil {
			c := s.of(a)
			c.NTPServers = append(c.NTPServers, v1alpha2.Timeserver(a.String()))
		} else {
			l.addf(fmt.Sprintf("%s.ntpServers[%d]", p, i), "%q is not an IP address and is left out", n)
		}
	}
	for i, r := range ip.ClasslessStaticRoutes {
		router, err1 := netip.ParseAddr(r.Router)
		dest, err2 := netip.ParsePrefix(r.DestinationDescriptor)
		if err1 != nil || err2 != nil || router.Is4() != dest.Addr().Is4() {
			l.addf(fmt.Sprintf("%s.classlessStaticRoutes[%d]", p, i), "the route is not a CIDR with a router of its family and is left out")
			continue
		}
		c := s.of(router)
		c.ClasslessStaticRoutes = append(c.ClasslessStaticRoutes, v1alpha2.ClasslessStaticRoute{DestinationDescriptor: r.DestinationDescriptor, Router: r.Router})
	}
}
