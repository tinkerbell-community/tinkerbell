package main

import (
	"net"
	"testing"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

func TestIsDefaultRoute(t *testing.T) {
	cidr := func(s string) *net.IPNet {
		_, n, err := net.ParseCIDR(s)
		if err != nil {
			t.Fatal(err)
		}
		return n
	}
	gw4, gw6 := net.ParseIP("192.0.2.1"), net.ParseIP("2001:db8::1")
	tests := map[string]struct {
		family int
		route  netlink.Route
		want   bool
	}{
		"v4 Dst omitted":                    {unix.AF_INET, netlink.Route{Gw: gw4}, true},
		"v4 Dst omitted, no gateway":        {unix.AF_INET, netlink.Route{}, true},
		"v4 zero network with a gateway":    {unix.AF_INET, netlink.Route{Dst: cidr("0.0.0.0/0"), Gw: gw4}, true},
		"v4 zero network without a gateway": {unix.AF_INET, netlink.Route{Dst: cidr("0.0.0.0/0")}, false},
		"v4 connected network":              {unix.AF_INET, netlink.Route{Dst: cidr("192.0.2.0/24")}, false},
		"v4 network through a gateway":      {unix.AF_INET, netlink.Route{Dst: cidr("198.51.100.0/24"), Gw: gw4}, false},
		"v6 Dst omitted with a gateway":     {unix.AF_INET6, netlink.Route{Gw: gw6}, true},
		"v6 Dst omitted without a gateway":  {unix.AF_INET6, netlink.Route{}, false},
		"v6 zero network with a gateway":    {unix.AF_INET6, netlink.Route{Dst: cidr("::/0"), Gw: gw6}, false},
		"v6 connected network":              {unix.AF_INET6, netlink.Route{Dst: cidr("2001:db8::/64")}, false},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := isDefaultRoute(tt.family, tt.route); got != tt.want {
				t.Errorf("isDefaultRoute() = %v, want %v", got, tt.want)
			}
		})
	}
}
