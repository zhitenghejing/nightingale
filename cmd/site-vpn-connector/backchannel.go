package main

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"syscall"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

// Fixed targets belong to the deployment, never to a browser or GVA response.
type routes struct {
	control, issuer, trustedIssuer, lanBind, lanApp, lanIP string
}

func (r routes) validate(origin string) error {
	for _, addr := range []string{r.control, r.issuer, r.lanApp, r.lanBind} {
		if addr == "" {
			continue
		}
		host, port, err := net.SplitHostPort(addr)
		if err != nil || !safeHost(host) || !portOK(port) || origin == "" {
			return errors.New("fixed site routes require a GVA origin and host:port")
		}
	}
	if r.trustedIssuer != "" && !issuerURL(r.trustedIssuer) || (r.lanBind != "" || r.issuer != "") && r.trustedIssuer == "" {
		return errors.New("configure the trusted HTTPS Keycloak issuer")
	}
	if r.lanBind != "" {
		host, _, _ := net.SplitHostPort(r.lanBind)
		if host == "0.0.0.0" {
			host = r.lanIP
		}
		ip, err := netip.ParseAddr(host)
		if err != nil || !ip.Is4() || !ip.IsPrivate() && !ip.IsLoopback() {
			return errors.New("publish the TLS relay on a private LAN IPv4 address")
		}
	}
	if r.lanBind != "" && r.issuer == "" {
		return errors.New("configure the fixed Keycloak TLS target")
	}
	return nil
}

func (r routes) accepts(a *sitevpn.Access) bool {
	return a == nil || r.trustedIssuer == "" || r.trustedIssuer == a.Issuer
}

func (c *connector) rotateAccessLocked() {
	var next *sitevpn.Installation
	if !c.disabled {
		next = c.credential.installation()
	}
	if next != nil && c.access != nil && c.access.Revision == next.Revision {
		return
	}
	if c.stopAccess != nil {
		c.stopAccess()
		c.accessCtx, c.stopAccess = nil, nil
	}
	c.access = next
	if next != nil {
		c.accessCtx, c.stopAccess = context.WithDeadline(context.Background(), next.Access.ExpiresAt)
	}
}

func (c *connector) activeAccess() (*sitevpn.Installation, context.Context) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.accessCtx == nil || c.accessCtx.Err() != nil {
		return nil, nil
	}
	return c.access, c.accessCtx
}

// Page-selected issuers cannot open a tunnel to loopback, metadata or an
// intranet host. Check the actual resolved IP on every new connection.
func publicSiteAddress(_, address string, _ syscall.RawConn) error {
	a, err := netip.ParseAddrPort(address)
	ip := a.Addr().Unmap()
	if err != nil || !ip.IsGlobalUnicast() || ip.IsPrivate() || netip.MustParsePrefix("100.64.0.0/10").Contains(ip) {
		return errors.New("untrusted site route address")
	}
	return nil
}

func (c *connector) dialSite(ctx context.Context, route string, a sitevpn.Access) (net.Conn, error) {
	var fixed, origin, automatic string
	switch route {
	case sitevpn.Control:
		fixed, origin, automatic = c.routes.control, a.ControlOrigin, a.ControlTarget
	case sitevpn.Issuer:
		if c.routes.trustedIssuer != "" && c.routes.trustedIssuer != a.Issuer {
			return nil, errors.New("untrusted issuer")
		}
		fixed, origin, automatic = c.routes.issuer, a.Issuer, a.IssuerTarget
	default:
		return nil, errors.New("unrecognized site route")
	}
	if automatic != "" && (fixed == "" || fixed == automatic) {
		return c.dialVPN(ctx, a, automatic)
	}
	dialer := &net.Dialer{Timeout: 5 * time.Second}
	if fixed == "" {
		u, err := url.Parse(origin)
		if err != nil || u.Scheme != "https" || u.Hostname() == "" {
			return nil, errors.New("invalid site route")
		}
		port := u.Port()
		if port == "" {
			port = "443"
		}
		fixed = net.JoinHostPort(u.Hostname(), port)
		dialer.Control = publicSiteAddress
		if c.origin != "" {
			dialer.Control = checkGVADestination
		}
		if c.customCA && loopbackAddress(fixed) {
			v, _, _ := c.snapshot()
			if u, err := url.Parse(v.GVAOrigin); err == nil && loopbackAddress(u.Host) {
				dialer.Control = onlyLoopback
			}
		}
	}
	return dialer.DialContext(ctx, "tcp", fixed)
}

// Only the private Unix socket offers these two routes. The request contains
// a configuration revision, never a client-supplied destination.
func (c *connector) backchannel(w http.ResponseWriter, r *http.Request) {
	inst, ctx := c.activeAccess()
	if inst == nil || r.Header.Get("If-Match") != inst.Revision || r.Header.Get("Upgrade") != "site-tls" {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	conn, err := c.dialSite(ctx, r.PathValue("route"), inst.Access)
	if err != nil {
		w.WriteHeader(http.StatusBadGateway)
		return
	}
	defer conn.Close()
	client, rw, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if rw.Reader.Buffered() != 0 {
		return
	}
	if _, err = io.WriteString(client, "HTTP/1.1 101 Switching Protocols\r\nConnection: Upgrade\r\nUpgrade: site-tls\r\n\r\n"); err != nil {
		return
	}
	_ = client.SetDeadline(time.Time{})
	bridge(ctx, client, conn)
}

func bridge(ctx context.Context, client, server net.Conn) {
	stop := context.AfterFunc(ctx, func() { _ = client.Close(); _ = server.Close() })
	defer stop()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(server, client)
		_ = server.Close()
		close(done)
	}()
	_, _ = io.Copy(client, server)
	_ = client.Close()
	<-done
}
