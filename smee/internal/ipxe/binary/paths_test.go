package binary

import (
	"net"
	"testing"

	"github.com/tinkerbell/tinkerbell/smee/internal/dhcp"
)

func TestParsePXELinuxPath(t *testing.T) {
	tests := map[string]struct {
		name     string
		wantType uint8
		wantMAC  string
		wantOK   bool
	}{
		"ethernet with dashes":     {name: "pxelinux.cfg/01-00-11-22-33-44-55", wantType: 1, wantMAC: "00:11:22:33:44:55", wantOK: true},
		"ethernet with colons":     {name: "pxelinux.cfg/01-00:11:22:33:44:55", wantType: 1, wantMAC: "00:11:22:33:44:55", wantOK: true},
		"token ring":               {name: "pxelinux.cfg/06-00:11:22:33:44:55", wantType: 6, wantMAC: "00:11:22:33:44:55", wantOK: true},
		"uppercase hex":            {name: "pxelinux.cfg/0A-AA:BB:CC:DD:EE:FF", wantType: 10, wantMAC: "aa:bb:cc:dd:ee:ff", wantOK: true},
		"missing hardware type":    {name: "pxelinux.cfg/00:11:22:33:44:55"},
		"one digit hardware type":  {name: "pxelinux.cfg/1-00:11:22:33:44:55"},
		"three digit hardware":     {name: "pxelinux.cfg/001-00:11:22:33:44:55"},
		"non-hex hardware type":    {name: "pxelinux.cfg/ZZ-00:11:22:33:44:55"},
		"wrong prefix":             {name: "ipxe.cfg/01-00:11:22:33:44:55"},
		"not a MAC":                {name: "pxelinux.cfg/01-invalid-mac"},
		"default config":           {name: "pxelinux.cfg/default"},
		"leading slash":            {name: "/pxelinux.cfg/01-00-11-22-33-44-55"},
		"trailing garbage":         {name: "pxelinux.cfg/01-00-11-22-33-44-55/x"},
		"empty":                    {name: ""},
		"hardware type with space": {name: "pxelinux.cfg/0 -00-11-22-33-44-55"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			hwType, mac, ok := ParsePXELinuxPath(tt.name)
			if ok != tt.wantOK {
				t.Fatalf("ok = %v, want %v", ok, tt.wantOK)
			}
			if !ok {
				return
			}
			if hwType != tt.wantType || mac.String() != tt.wantMAC {
				t.Errorf("= %d, %v; want %d, %s", hwType, mac, tt.wantType, tt.wantMAC)
			}
		})
	}
}

// What DHCP option 209 announces is what the parser reads.
func TestPXELinuxPathRoundTrip(t *testing.T) {
	mac := net.HardwareAddr{0x0a, 0xbb, 0xcc, 0xdd, 0xee, 0xff}
	name := dhcp.PXELinuxPath(1, mac)
	if name != "pxelinux.cfg/01-0a-bb-cc-dd-ee-ff" {
		t.Fatalf("PXELinuxPath = %q", name)
	}
	hwType, got, ok := ParsePXELinuxPath(name)
	if !ok || hwType != 1 || got.String() != mac.String() {
		t.Errorf("ParsePXELinuxPath(%q) = %d, %v, %v", name, hwType, got, ok)
	}
}

func TestSplitIdentityPath(t *testing.T) {
	tests := map[string]struct {
		name     string
		wantID   string
		wantRest string
		wantOK   bool
	}{
		"serial":                 {name: "abcdef01/vmlinuz-aarch64", wantID: "abcdef01", wantRest: "vmlinuz-aarch64", wantOK: true},
		"twelve hex":             {name: "AABBCCDDEEFF/initramfs", wantID: "AABBCCDDEEFF", wantRest: "initramfs", wantOK: true},
		"dashed MAC":             {name: "dc-a6-32-01-02-03/vmlinuz-aarch64", wantID: "dc-a6-32-01-02-03", wantRest: "vmlinuz-aarch64", wantOK: true},
		"doubled slash":          {name: "dc-a6-32-01-02-03//config.txt", wantID: "dc-a6-32-01-02-03", wantRest: "config.txt", wantOK: true},
		"nested rest":            {name: "abcdef01/sub/dir/file", wantID: "abcdef01", wantRest: "sub/dir/file", wantOK: true},
		"no prefix":              {name: "vmlinuz-x86_64"},
		"too short for a serial": {name: "abcdef0/x"},
		"too long for a serial":  {name: "abcdef0123456/x"},
		"not hex":                {name: "ghijklmn/x"},
		"no file":                {name: "abcdef01/"},
		"parent first":           {name: "../abcdef01/x"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			id, rest, ok := SplitIdentityPath(tt.name)
			if ok != tt.wantOK || id != tt.wantID || rest != tt.wantRest {
				t.Errorf("= %q, %q, %v; want %q, %q, %v", id, rest, ok, tt.wantID, tt.wantRest, tt.wantOK)
			}
		})
	}
}

func TestParseRPiConfigPath(t *testing.T) {
	tests := map[string]struct {
		name     string
		wantID   string
		wantFile string
		wantOK   bool
	}{
		"config by serial":    {name: "abcdef01/config.txt", wantID: "abcdef01", wantFile: "config.txt", wantOK: true},
		"cmdline by MAC":      {name: "b8-27-eb-00-00-01/cmdline.txt", wantID: "b8-27-eb-00-00-01", wantFile: "cmdline.txt", wantOK: true},
		"doubled slash":       {name: "b8-27-eb-00-00-01//config.txt", wantID: "b8-27-eb-00-00-01", wantFile: "config.txt", wantOK: true},
		"other file":          {name: "abcdef01/start4.elf"},
		"nested config":       {name: "abcdef01/sub/config.txt"},
		"no identity":         {name: "config.txt"},
		"config.txt as a dir": {name: "abcdef01/config.txt/x"},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			id, file, ok := ParseRPiConfigPath(tt.name)
			if ok != tt.wantOK || id != tt.wantID || file != tt.wantFile {
				t.Errorf("= %q, %q, %v; want %q, %q, %v", id, file, ok, tt.wantID, tt.wantFile, tt.wantOK)
			}
		})
	}
}
