package hardware

import (
	"net"
	"strings"

	"github.com/tinkerbell/tinkerbell/smee/internal/dhcp"
)

// The console kernel arguments each boot path hands a client that has none of
// its own. Linux makes the last console= its /dev/console. A Hardware's own
// console (see ConsoleFor) replaces them.
const (
	// ConsoleHook is the default of the Hook iPXE script.
	ConsoleHook = "console=tty0 console=ttyS1,115200"
	// ConsoleStatic is the default of the static iPXE script, for a client
	// that is not a Raspberry Pi.
	ConsoleStatic = "console=tty0 console=ttyS0,115200 console=ttyS1,115200"
	// ConsoleStaticPi is the static script's default for a Raspberry Pi.
	ConsoleStaticPi = "console=tty1 console=ttyAMA0,115200"
	// ConsoleStaticPi5 is the static script's default for a Raspberry Pi 5,
	// which has a dedicated debug UART.
	ConsoleStaticPi5 = "console=tty1 console=ttyAMA10,115200"
	// ConsolePXELinux is the default of the generated pxelinux.cfg.
	ConsolePXELinux = "console=tty1 console=ttyAMA0,115200"
	// ConsoleRPi is the default of the generated Raspberry Pi cmdline.txt.
	ConsoleRPi = "console=serial0,115200 console=tty1"
	// ConsoleISO is the default patched into an ISO's kernel command line.
	ConsoleISO = "console=ttyAMA0 console=ttyS0 console=tty0 console=tty1 console=ttyS1"
)

// FacilityConsole returns the console= arguments a Hardware's facility holds,
// or "" when it holds none. The Hardware has no dedicated field for a console;
// the facility has always been where one is set per Hardware, as extra words:
// "dc1 console=ttyS0,9600".
func FacilityConsole(facility string) string {
	var consoles []string
	for _, f := range strings.Fields(facility) {
		if strings.HasPrefix(f, "console=") {
			consoles = append(consoles, f)
		}
	}
	return strings.Join(consoles, " ")
}

// ConsoleFor returns the console kernel arguments for a client with the
// facility: the console the Hardware sets, else def.
func ConsoleFor(facility, def string) string {
	if c := FacilityConsole(facility); c != "" {
		return c
	}
	return def
}

// Console is ConsoleFor for the Hardware i describes.
func (i Info) Console(def string) string { return ConsoleFor(i.Facility, def) }

// BoardConsole returns the default console for the board identified by mac,
// for a client without Hardware: Raspberry Pi 5 boards use the debug UART,
// other Raspberry Pi boards the GPIO-header UART, everything else, including
// an unknown or nil mac, the standard serial consoles.
func BoardConsole(mac net.HardwareAddr) string {
	switch {
	case dhcp.IsRaspberryPI5(mac):
		return ConsoleStaticPi5
	case dhcp.IsRaspberryPI(mac):
		return ConsoleStaticPi
	default:
		return ConsoleStatic
	}
}
