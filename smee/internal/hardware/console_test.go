package hardware

import (
	"net"
	"testing"
)

func TestFacilityConsole(t *testing.T) {
	tests := map[string]string{
		"":                                       "",
		"onprem":                                 "",
		"console=ttyS1":                          "console=ttyS1",
		"dc1 console=ttyS0,9600":                 "console=ttyS0,9600",
		"dc1 console=tty0  console=ttyS1,115200": "console=tty0 console=ttyS1,115200",
		"myconsole=x":                            "",
		"dc1 notconsole=ttyS0":                   "",
	}
	for facility, want := range tests {
		if got := FacilityConsole(facility); got != want {
			t.Errorf("FacilityConsole(%q) = %q, want %q", facility, got, want)
		}
	}
}

func TestConsoleFor(t *testing.T) {
	if got := ConsoleFor("dc1", ConsoleHook); got != ConsoleHook {
		t.Errorf("without a console in the facility = %q, want the default", got)
	}
	if got := ConsoleFor("dc1 console=ttyS0,9600", ConsoleHook); got != "console=ttyS0,9600" {
		t.Errorf("with a console in the facility = %q, want it", got)
	}
	if got := (Info{Facility: "console=ttyS2"}).Console(ConsoleISO); got != "console=ttyS2" {
		t.Errorf("Info.Console = %q, want console=ttyS2", got)
	}
}

func TestBoardConsole(t *testing.T) {
	tests := map[string]string{
		"88:a2:9e:00:00:00": ConsoleStaticPi5,
		"b8:27:eb:00:00:00": ConsoleStaticPi,
		"de:ed:be:ef:fe:ed": ConsoleStatic,
	}
	for mac, want := range tests {
		hw, _ := net.ParseMAC(mac)
		if got := BoardConsole(hw); got != want {
			t.Errorf("BoardConsole(%s) = %q, want %q", mac, got, want)
		}
	}
	if got := BoardConsole(nil); got != ConsoleStatic {
		t.Errorf("BoardConsole(nil) = %q, want the standard consoles", got)
	}
}
