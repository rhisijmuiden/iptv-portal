// Package netguard keeps outgoing connections that a third party can steer
// away from addresses that are never a stream source: cloud metadata
// services, link-local and multicast addresses, and, unless allowed, the
// machine itself.
//
// The check runs on the address that is actually dialled, after DNS, so it
// also covers redirects and host names that resolve to such an address.
package netguard

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"syscall"
)

// ErrBlocked is returned when a connection to a refused address is tried.
var ErrBlocked = errors.New("address not allowed")

// Blocked reports whether ip may not be connected to. Loopback addresses
// are only allowed when allowLoopback is set.
func Blocked(ip netip.Addr, allowLoopback bool) bool {
	ip = ip.Unmap()
	switch {
	case !ip.IsValid(), ip.IsUnspecified(), ip.IsMulticast(),
		ip.IsLinkLocalUnicast(), ip.IsLinkLocalMulticast(), ip.IsInterfaceLocalMulticast():
		return true
	case ip.IsLoopback():
		return !allowLoopback
	}
	for _, p := range extra {
		if p.Contains(ip) {
			return true
		}
	}
	return false
}

// extra holds metadata addresses outside the link-local ranges.
var extra = []netip.Prefix{
	netip.MustParsePrefix("100.100.100.200/32"), // Alibaba Cloud metadata
	netip.MustParsePrefix("fd00:ec2::254/128"),  // AWS metadata over IPv6
	netip.MustParsePrefix("0.0.0.0/8"),
}

// Control returns a net.Dialer Control function that refuses blocked
// addresses.
func Control(allowLoopback bool) func(network, address string, c syscall.RawConn) error {
	return func(network, address string, _ syscall.RawConn) error {
		host, _, err := net.SplitHostPort(address)
		if err != nil {
			return err
		}
		ip, err := netip.ParseAddr(host)
		if err != nil {
			return fmt.Errorf("%w: %s", ErrBlocked, host)
		}
		if Blocked(ip, allowLoopback) {
			return fmt.Errorf("%w: %s", ErrBlocked, ip)
		}
		return nil
	}
}

// IsLoopbackHost reports whether host (without port) names this machine.
func IsLoopbackHost(host string) bool {
	if host == "localhost" {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.Unmap().IsLoopback()
}
