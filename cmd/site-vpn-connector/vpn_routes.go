package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

func validVPNRoutes(a sitevpn.Access, address string) bool {
	if a.VPNSubnet == "" && a.ControlTarget == "" && a.IssuerTarget == "" {
		return true
	}
	subnet, err := netip.ParsePrefix(a.VPNSubnet)
	if err != nil || !subnet.Addr().Is4() || !subnet.Addr().IsPrivate() || subnet.Bits() < 16 || subnet.Bits() > 29 || subnet.Masked().String() != a.VPNSubnet {
		return false
	}
	client, err := netip.ParseAddr(address)
	gateway := subnet.Addr().Next()
	if err != nil || !subnet.Contains(client) || client == subnet.Addr() || client == gateway || !subnet.Contains(client.Next()) {
		return false
	}
	for _, target := range []string{a.ControlTarget, a.IssuerTarget} {
		dst, err := netip.ParseAddrPort(target)
		if err != nil || dst.String() != target || dst.Addr() != gateway || dst.Port() == 0 {
			return false
		}
	}
	return a.ControlTarget != a.IssuerTarget
}

// OpenVPN topology subnet installs the connected route. Bind both source and
// device so a missing or overlapping route cannot send traffic onto the LAN.
func (c *connector) dialVPN(ctx context.Context, a sitevpn.Access, target string) (net.Conn, error) {
	c.mu.RLock()
	address := c.credential.TunnelAddress
	ready := c.connected && !c.disabled && c.access != nil && c.access.Access == a
	c.mu.RUnlock()
	if !ready || !validVPNRoutes(a, address) || (target != a.ControlTarget && target != a.IssuerTarget) || !c.tunnelConnected(address) {
		return nil, errors.New("VPN route unavailable")
	}
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(address)}, Control: bindTunnel}
	return d.DialContext(ctx, "tcp4", target)
}
