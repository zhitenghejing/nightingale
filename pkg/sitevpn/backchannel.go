package sitevpn

import (
	"bufio"
	"context"
	"crypto/tls"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	Control = "control"
	Issuer  = "issuer"
)

// SiteClient dials a named connector route through the local socket. TLS, host,
// path validation and the client private key stay inside the center process.
func SiteClient(socket, revision, route, origin string, config *tls.Config) *http.Client {
	authority, err := url.Parse(origin)
	if err != nil || authority.Scheme != "https" || authority.Hostname() == "" || authority.User != nil {
		authority = nil
	}
	tr := &http.Transport{
		Proxy: nil, TLSClientConfig: config, TLSHandshakeTimeout: 5 * time.Second, IdleConnTimeout: 30 * time.Second,
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return dialRoute(ctx, socket, revision, route)
		},
	}
	return &http.Client{
		Transport: &boundRoute{authority: authority, route: route, transport: tr},
		Timeout:   8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
}

type boundRoute struct {
	authority *url.URL
	route     string
	transport *http.Transport
}

func (b *boundRoute) CloseIdleConnections() { b.transport.CloseIdleConnections() }

func (b *boundRoute) RoundTrip(req *http.Request) (*http.Response, error) {
	u := req.URL
	if b.authority == nil || u.Scheme != "https" || u.Host != b.authority.Host || req.Host != "" && req.Host != u.Host || u.User != nil ||
		u.RawPath != "" || path.Clean(u.Path) != u.Path || strings.ContainsAny(u.Path, "\\%") {
		return nil, errors.New("untrusted site request")
	}
	switch b.route {
	case Control:
		if !strings.HasPrefix(u.Path, "/api/site-control/agent/") {
			return nil, errors.New("untrusted control endpoint")
		}
	case Issuer:
		if !strings.HasPrefix(u.Path, b.authority.Path+"/") {
			return nil, errors.New("untrusted issuer endpoint")
		}
	default:
		return nil, errors.New("unknown site route")
	}
	return b.transport.RoundTrip(req)
}

func dialRoute(ctx context.Context, socket, revision, route string) (net.Conn, error) {
	if b, err := hex.DecodeString(revision); err != nil || len(b) != 32 || route != Control && route != Issuer {
		return nil, errors.New("invalid site route")
	}
	conn, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "unix", socket)
	if err != nil {
		return nil, err
	}
	_ = conn.SetDeadline(time.Now().Add(6 * time.Second))
	_, err = fmt.Fprintf(conn, "GET /site-access/%s HTTP/1.1\r\nHost: connector\r\nConnection: Upgrade\r\nUpgrade: site-tls\r\nIf-Match: %s\r\n\r\n", route, revision)
	if err == nil {
		reader := bufio.NewReader(conn)
		resp, err := http.ReadResponse(reader, nil)
		if err == nil && resp.StatusCode == http.StatusSwitchingProtocols && resp.Header.Get("Upgrade") == "site-tls" && reader.Buffered() == 0 {
			_ = conn.SetDeadline(time.Time{})
			return conn, nil
		}
	}
	_ = conn.Close()
	return nil, errors.New("site route unavailable")
}
