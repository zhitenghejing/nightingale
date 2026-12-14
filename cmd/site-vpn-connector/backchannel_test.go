package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

func TestBackchannelPinsTLSAuthorityAndRevision(t *testing.T) {
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "example.com" || r.Host != "example.com:30445" {
			t.Error("TLS authority was rewritten")
		}
		w.WriteHeader(204)
	}))
	defer service.Close()
	c, socket := connectForTest(t, service, t.TempDir())
	c.routes.control = service.Listener.Addr().String()
	c.credential.SiteAccess = &sitevpn.Access{Version: 1, ControlOrigin: "https://example.com:30445", Issuer: "https://auth.example.org/realms/gva-local", ExpiresAt: time.Now().Add(time.Hour)}
	c.rotateAccessLocked()
	inst := c.installed()
	pool := x509.NewCertPool()
	pool.AddCert(service.Certificate())
	client := sitevpn.SiteClient(socket, inst.Revision, sitevpn.Control, inst.Access.ControlOrigin, &tls.Config{RootCAs: pool})
	defer client.CloseIdleConnections()
	get := func(url string, allowed bool) {
		t.Helper()
		resp, err := client.Get(url)
		if err == nil {
			defer resp.Body.Close()
		}
		if (err == nil) != allowed || (err == nil && resp.StatusCode != 204) {
			t.Fatalf("unexpected backchannel result %q: %v", url, err)
		}
	}
	get("https://example.com:30445/api/site-control/agent/snapshot", true)
	get("http://example.com:30445/", false)
	get("https://example.com/", false)
	get("https://127.0.0.1:30445/", false)
	get("https://example.com:30445/unrelated", false)
	untrusted := sitevpn.SiteClient(socket, inst.Revision, sitevpn.Control, inst.Access.ControlOrigin, &tls.Config{})
	if _, err := untrusted.Get("https://example.com:30445/api/site-control/agent/snapshot"); err == nil {
		t.Error("skipped TLS verification")
	}
	c.mu.Lock()
	c.disabled = true
	c.rotateAccessLocked()
	c.mu.Unlock()
	get("https://example.com:30445/api/site-control/agent/snapshot", false)
	if _, err := sitevpn.ReadInstallation(context.Background(), socket); err != nil {
		t.Fatal(err)
	}
}

func TestFixedRoutesNeedPinnedTrust(t *testing.T) {
	for _, route := range []routes{
		{control: "10.10.12.1:30445"},
		{issuer: "10.10.12.1:30446"},
		{lanBind: "0.0.0.0:443"},
	} {
		if _, err := newConnector(connectorSettings{directory: t.TempDir(), port: "8443", routes: route}); err == nil {
			t.Errorf("accepted unpinned private route %+v", route)
		}
	}
}

func TestPageSelectedBackchannelRejectsPrivateTargets(t *testing.T) {
	for _, dest := range []string{"127.0.0.1:1234", "169.254.169.254:80", "[::1]:443", "[::ffff:10.10.12.1]:30445", "100.64.1.2:443", "192.168.0.30:17000", "[fc00::15]:443", "[fe80::1]:443"} {
		if err := publicSiteAddress("tcp", dest, nil); err == nil {
			t.Errorf("unexpected unpinned backchannel to %s", dest)
		}
	}
}
