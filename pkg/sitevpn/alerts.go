package sitevpn

import (
	"context"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
)

const AlertPath = "/api/site-control/alerts/ingest"
const AlertPort = 9444

// IsAlertEndpoint recognizes VPN URL candidates. Only the connector knows
// which gateway is authorized by the current pairing.
func IsAlertEndpoint(u *url.URL) bool {
	target, err := netip.ParseAddrPort(u.Host)
	return err == nil && target.String() == u.Host && target.Addr().Is4() && target.Addr().IsPrivate() &&
		target.Port() == AlertPort && u.Path == AlertPath && u.RawPath == "" &&
		u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == ""
}

type alertSocketKey struct{}

func WithAlertSocket(ctx context.Context, socket string) context.Context {
	return context.WithValue(ctx, alertSocketKey{}, socket)
}

// AlertClient sends only over the local control socket. A missing or stopped
// connector must never fall back to the host's network or proxy.
func AlertClient(ctx context.Context) (*http.Client, error) {
	socket, _ := ctx.Value(alertSocketKey{}).(string)
	socket = Socket(socket)
	if socket == "" {
		return nil, errors.New("VPN alert delivery requires a site connector")
	}
	return socketClient(socket), nil
}
