package script

import (
	"net"
	"strings"
	"testing"

	"github.com/go-logr/logr"
	"github.com/tinkerbell/tinkerbell/smee/internal/hardware"
	"go.opentelemetry.io/otel/trace"
)

// The console a Hardware sets in its facility ("<code> console=ttyS0,9600") reaches every generated
// boot config; without one each keeps its default.
func TestGeneratedConfigsUseTheHardwareConsole(t *testing.T) {
	mac := net.HardwareAddr{0xb8, 0x27, 0xeb, 0x00, 0x00, 0x01}
	h := Handler{Logger: logr.Discard(), OSIEURL: "http://127.1.1.1"}
	hwWith := hardware.Info{MACAddress: mac, Arch: "aarch64", AllowNetboot: true, Facility: "dc1 console=ttyS0,9600 console=tty1"}
	hwWithout := hardware.Info{MACAddress: mac, Arch: "aarch64", AllowNetboot: true, Facility: "dc1"}

	const own = "console=ttyS0,9600 console=tty1"
	tests := map[string]struct {
		render      func(hardware.Info) (string, error)
		wantDefault string
	}{
		"hook script": {
			render: func(hw hardware.Info) (string, error) {
				return h.defaultScript(trace.SpanFromContext(t.Context()), hw, h.settingsFor(ipv4))
			},
			wantDefault: "console=tty0 console=ttyS1,115200",
		},
		"pxelinux.cfg": {
			render: func(hw hardware.Info) (string, error) {
				return h.tftpConfig(trace.SpanFromContext(t.Context()), hw, pxeTemplate)
			},
			wantDefault: "console=tty1 console=ttyAMA0,115200",
		},
		"cmdline.txt": {
			render: func(hw hardware.Info) (string, error) {
				return h.tftpConfig(trace.SpanFromContext(t.Context()), hw, rpiCmdlineTemplate)
			},
			wantDefault: "console=serial0,115200 console=tty1",
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := tt.render(hwWith)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, " "+own) || strings.Contains(got, tt.wantDefault) {
				t.Errorf("with a Hardware console, want %q and not %q in:\n%s", own, tt.wantDefault, got)
			}
			got, err = tt.render(hwWithout)
			if err != nil {
				t.Fatal(err)
			}
			if !strings.Contains(got, tt.wantDefault) || strings.Contains(got, own) {
				t.Errorf("without one, want %q and not %q in:\n%s", tt.wantDefault, own, got)
			}
		})
	}
}
