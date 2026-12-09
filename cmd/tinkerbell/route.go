package main

import (
	"fmt"
	"net"

	"github.com/vishvananda/netlink"
	"golang.org/x/sys/unix"
)

// defaultRouteLinks returns, in route order, the interfaces in this network namespace that carry a
// default route of the family (unix.AF_INET or unix.AF_INET6). An interface appears once per
// default route it carries.
func defaultRouteLinks(family int) ([]*net.Interface, error) {
	routes, err := netlink.RouteList(nil, family)
	if err != nil {
		return nil, fmt.Errorf("list routes: %w", err)
	}
	var links []*net.Interface
	for _, r := range routes {
		if !isDefaultRoute(family, r) {
			continue
		}
		iface, err := net.InterfaceByIndex(r.LinkIndex)
		if err != nil {
			return nil, fmt.Errorf("interface by index %d: %w", r.LinkIndex, err)
		}
		links = append(links, iface)
	}

	return links, nil
}

// isDefaultRoute reports whether r is a default route of the family.
//
// An IPv4 route counts when Dst is nil (the kernel omitted it) or when Dst is the zero network and
// Gw is set, which tells a default route from a connected one. An IPv6 route counts when Dst is
// nil and Gw is set.
func isDefaultRoute(family int, r netlink.Route) bool {
	if family == unix.AF_INET6 {
		return r.Dst == nil && r.Gw != nil
	}

	return r.Dst == nil || (r.Dst.IP.Equal(net.IPv4zero) && r.Gw != nil)
}
