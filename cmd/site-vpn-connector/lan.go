package main

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"strings"
	"time"
)

// Inspect only ClientHello. The browser negotiates TLS with the pinned
// service, so this relay never sees passwords, tokens or decrypted HTTP.
type helloConn struct {
	net.Conn
	in io.Reader
}

func (c helloConn) Read(b []byte) (int, error)  { return c.in.Read(b) }
func (c helloConn) Write(b []byte) (int, error) { return len(b), nil }

func clientHello(ctx context.Context, conn net.Conn) (string, []byte) {
	var sni string
	var parsed bool
	var data bytes.Buffer
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	probe := helloConn{conn, io.TeeReader(io.LimitReader(conn, 65536), &data)}
	server := tls.Server(probe, &tls.Config{
		MinVersion: tls.VersionTLS12,
		GetConfigForClient: func(hello *tls.ClientHelloInfo) (*tls.Config, error) {
			parsed = true
			sni = strings.ToLower(hello.ServerName)
			return nil, errors.New("finished reading TLS client hello")
		},
	})
	_ = server.HandshakeContext(ctx)
	if !parsed {
		return "", nil
	}
	return sni, data.Bytes()
}

func (c *connector) routeLAN(client net.Conn) {
	defer client.Close()
	inst, ctx := c.activeAccess()
	if inst == nil || inst.Access.Issuer != c.routes.trustedIssuer || c.routes.issuer == "" {
		return
	}
	peer, err := netip.ParseAddrPort(client.RemoteAddr().String())
	if err != nil || !peer.Addr().Unmap().IsPrivate() && !peer.Addr().Unmap().IsLoopback() {
		return
	}
	v, _, _ := c.snapshot()
	if dest, err := netip.ParseAddrPort(client.LocalAddr().String()); err != nil || dest.Addr().Unmap().String() == v.TunnelAddress {
		return
	}
	name, hello := clientHello(ctx, client)
	if name == "" || ctx.Err() != nil {
		return
	}
	auth, _ := url.Parse(c.routes.trustedIssuer)
	app, _ := url.Parse(inst.Access.RemoteOrigin)
	var target string
	switch {
	case auth != nil && name == strings.ToLower(auth.Hostname()):
		if inst.Access.IssuerTarget == c.routes.issuer {
			upstream, err := c.dialVPN(ctx, inst.Access, c.routes.issuer)
			if err == nil {
				relayHello(ctx, client, upstream, hello)
			}
			return
		}
		target = c.routes.issuer
	case app != nil && name == strings.ToLower(app.Hostname()) && c.routes.lanApp != "":
		target = c.routes.lanApp
	default:
		return
	}
	forwardTLS(ctx, client, target, hello)
}

// A misconfigured relay target must not expose a native HTTP listener to
// the tunnel. IP-based mTLS clients may omit SNI, but must still send TLS.
func forwardManaged(ctx context.Context, client net.Conn, target string) {
	defer client.Close()
	_, hello := clientHello(ctx, client)
	if len(hello) == 0 || ctx.Err() != nil {
		return
	}
	forwardTLS(ctx, client, target, hello)
}

func forwardTLS(ctx context.Context, client net.Conn, target string, hello []byte) {
	upstream, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
	if err != nil {
		return
	}
	relayHello(ctx, client, upstream, hello)
}

func relayHello(ctx context.Context, client, upstream net.Conn, hello []byte) {
	defer upstream.Close()
	_ = upstream.SetWriteDeadline(time.Now().Add(5 * time.Second))
	if _, err := upstream.Write(hello); err != nil {
		return
	}
	// Bound stalled sessions even if a client half-opens the connection.
	deadline := time.Now().Add(10 * time.Minute)
	_ = client.SetDeadline(deadline)
	_ = upstream.SetDeadline(deadline)
	bridge(ctx, client, upstream)
}

func (c *connector) serveLAN(ln net.Listener) {
	slots := make(chan struct{}, 128)
	for {
		client, err := ln.Accept()
		if err != nil {
			return
		}
		select {
		case slots <- struct{}{}:
			go func() {
				defer func() { <-slots }()
				c.routeLAN(client)
			}()
		default:
			_ = client.Close()
		}
	}
}

func (c *connector) reconcileLAN(ln net.Listener) net.Listener {
	if c.routes.lanBind == "" {
		return nil
	}
	inst, ctx := c.activeAccess()
	if inst == nil || ctx.Err() != nil || inst.Access.Issuer != c.routes.trustedIssuer {
		if ln != nil {
			_ = ln.Close()
		}
		ln = nil
	} else if ln == nil {
		ln, _ = net.Listen("tcp", c.routes.lanBind)
		if ln != nil {
			go c.serveLAN(ln)
		}
	}
	c.mu.Lock()
	c.lanReady = ln != nil
	c.mu.Unlock()
	return ln
}
