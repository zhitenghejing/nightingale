package main

import (
	"context"
	"errors"
	"net"
	"net/http"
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
	if !ready || target == "" || !validVPNRoutes(a, address) ||
		(target != a.ControlTarget && target != a.IssuerTarget && target != alertGateway(a)) || !c.tunnelConnected(address) {
		return nil, errors.New("VPN route unavailable")
	}
	d := net.Dialer{Timeout: 5 * time.Second, LocalAddr: &net.TCPAddr{IP: net.ParseIP(address)}, Control: bindTunnel}
	return d.DialContext(ctx, "tcp4", target)
}

func alertGateway(a sitevpn.Access) string {
	subnet, err := netip.ParsePrefix(a.VPNSubnet)
	if err != nil || !subnet.Addr().Is4() || !subnet.Addr().IsPrivate() {
		return ""
	}
	return netip.AddrPortFrom(subnet.Masked().Addr().Next(), sitevpn.AlertPort).String()
}

// The private socket accepts only an alert POST for the enrolled VPN gateway.
// Never forward arbitrary URLs or client headers, even on a trusted socket.
func (c *connector) forwardAlert(w http.ResponseWriter, r *http.Request) {
	inst, active := c.activeAccess()
	if inst == nil {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	target := alertGateway(inst.Access)
	if target == "" || r.Host != target || r.URL.RequestURI() != sitevpn.AlertPath {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(active, cancel)
	defer stop()
	body := http.MaxBytesReader(w, r.Body, 4<<20)
	out, err := http.NewRequestWithContext(ctx, http.MethodPost, "http://"+target+sitevpn.AlertPath, body)
	if err != nil {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	out.Header.Set("Content-Type", "application/json")
	out.Header.Set("Authorization", r.Header.Get("Authorization"))
	transport := &http.Transport{
		DisableKeepAlives: true,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return c.dialVPN(ctx, inst.Access, target)
		},
	}
	resp, err := transport.RoundTrip(out)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer resp.Body.Close()
	w.WriteHeader(resp.StatusCode)
}
