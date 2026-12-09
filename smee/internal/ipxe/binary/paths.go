package binary

import (
	"fmt"
	"net"
	"regexp"
)

// The request path shapes that identify a client by name: the pxelinux.cfg
// file u-boot and PXELINUX ask for, and the "<serial-or-MAC>/<file>" form the
// Raspberry Pi bootloader uses. Every route, handler and DHCP option that
// names or reads one of them goes through the functions below; the file name
// DHCP option 209 announces is built by dhcp.PXELinuxPath, which these parse.

var (
	// pxelinuxPathPattern matches pxelinux.cfg/<hwtype>-<mac>, where hwtype is
	// the two-digit hex ARP hardware type (RFC 2132, syslinux), "01" for
	// Ethernet.
	pxelinuxPathPattern = regexp.MustCompile(`^pxelinux\.cfg/([0-9a-fA-F]{2})-(.+)$`)

	// identityPathPattern matches "<id>/<rest>", where id is what firmware
	// prepends to the files it asks for: a Raspberry Pi serial number (8-12
	// hex characters) or a dash-separated MAC address. The bootloader of a
	// Raspberry Pi 5 also sends a doubled slash ("<id>//config.txt").
	identityPathPattern = regexp.MustCompile(`^([0-9a-fA-F]{8,12}|(?:[0-9a-fA-F]{2}-){3,5}[0-9a-fA-F]{2})/{1,2}(.+)$`)
)

// ParsePXELinuxPath splits pxelinux.cfg/<hwtype>-<mac> into the hardware type
// and the MAC address. The MAC address is parsed by net.ParseMAC, so any
// separator and either case is accepted; ok is false when name has another
// shape or the MAC address does not parse.
func ParsePXELinuxPath(name string) (hwType uint8, mac net.HardwareAddr, ok bool) {
	m := pxelinuxPathPattern.FindStringSubmatch(name)
	if m == nil {
		return 0, nil, false
	}
	var t uint8
	if _, err := fmt.Sscanf(m[1], "%02x", &t); err != nil {
		return 0, nil, false
	}
	mac, err := net.ParseMAC(m[2])
	if err != nil {
		return 0, nil, false
	}
	return t, mac, true
}

// SplitIdentityPath splits "<serial-or-MAC>/<rest>" (one or two slashes) into
// the identifier and the file the client asked for. ok is false when name
// carries no such prefix.
func SplitIdentityPath(name string) (id, rest string, ok bool) {
	m := identityPathPattern.FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	return m[1], m[2], true
}

// ParseRPiConfigPath recognises the two files the Raspberry Pi bootloader
// reads from the TFTP root of a client: "<id>/config.txt" and
// "<id>/cmdline.txt". file is the base name; id is the serial number or the
// dash-separated MAC address, left for the caller to resolve.
func ParseRPiConfigPath(name string) (id, file string, ok bool) {
	id, rest, ok := SplitIdentityPath(name)
	if !ok || (rest != "config.txt" && rest != "cmdline.txt") {
		return "", "", false
	}
	return id, rest, true
}
