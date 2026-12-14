package main

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

func TestLANForwardsOnlyTrustedKeycloakTLS(t *testing.T) {
	var received atomic.Int32
	idp := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "example.com" || r.Host != "example.com" {
			t.Error("TLS was redirected")
		}
		received.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer idp.Close()
	c, _ := connectForTest(t, idp, t.TempDir())
	issuer := "https://example.com/realms/gva-local"
	c.routes = routes{issuer: idp.Listener.Addr().String(), trustedIssuer: issuer, lanBind: "127.0.0.1:9443"}
	c.credential.SiteAccess = &sitevpn.Access{Version: 1, Issuer: issuer, RemoteOrigin: "https://local.example.org", ExpiresAt: time.Now().Add(time.Hour)}
	c.rotateAccessLocked()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.serveLAN(ln)
	roots := x509.NewCertPool()
	roots.AddCert(idp.Certificate())
	check := func(sni string, allow bool) {
		t.Helper()
		conn, err := tls.DialWithDialer(&net.Dialer{Timeout: 2 * time.Second}, "tcp", ln.Addr().String(), &tls.Config{ServerName: sni, RootCAs: roots})
		if !allow {
			if err == nil {
				conn.Close()
				t.Fatalf("untrusted SNI passed %q", sni)
			}
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		defer conn.Close()
		_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
		if !idp.Certificate().Equal(conn.ConnectionState().PeerCertificates[0]) {
			t.Error("wrong upstream certificate")
		}
		_, _ = io.WriteString(conn, "GET /realms/gva-local/ HTTP/1.1\r\nHost: example.com\r\nConnection: close\r\n\r\n")
		resp, err := http.ReadResponse(bufio.NewReader(conn), nil)
		if err != nil || resp.StatusCode != 204 {
			t.Fatalf("bad TLS response %v", err)
		}
		_ = resp.Body.Close()
	}
	check("example.com", true)
	check("evil.example.org", false)
	check("example.com.attacker.test", false)
	check("127.0.0.1", false)
	check("local.example.org", false)
	raw, err := net.DialTimeout("tcp", ln.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = raw.SetDeadline(time.Now().Add(time.Second))
	_, _ = io.WriteString(raw, "CONNECT example.com:443 HTTP/1.1\r\nHost: example.com:443\r\n\r\n")
	if n, _ := raw.Read(make([]byte, 256)); n != 0 {
		t.Error("accepted HTTP CONNECT")
	}
	raw.Close()
	c.mu.Lock()
	c.credential.SiteAccess = &sitevpn.Access{Version: 1, Issuer: "https://evil.example.org/realms/gva-local", ExpiresAt: time.Now().Add(time.Hour)}
	c.rotateAccessLocked()
	c.mu.Unlock()
	check("example.com", false)
	if received.Load() != 1 {
		t.Fatalf("forwarded %d requests", received.Load())
	}
}

func TestManagedVPNNeverForwardsPlainHTTP(t *testing.T) {
	var requests atomic.Int32
	app := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { requests.Add(1); w.WriteHeader(200) }))
	defer app.Close()
	client, server := net.Pipe()
	defer client.Close()
	go forwardManaged(context.Background(), server, app.Listener.Addr().String())
	_ = client.SetDeadline(time.Now().Add(time.Second))
	_, _ = io.WriteString(client, "GET /api/n9e/version HTTP/1.1\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n")
	if _, err := client.Read(make([]byte, 512)); err == nil || requests.Load() != 0 {
		t.Fatal("forwarded plaintext to a non-TLS backend")
	}
}

func TestLANBindingRequiresPrivateInterfaceAndPinnedIssuer(t *testing.T) {
	route := routes{issuer: "10.10.12.1:30446", trustedIssuer: "https://auth.example.org/realms/gva-local", lanBind: "0.0.0.0:17444"}
	for _, ip := range []string{"", "0.0.0.0", "8.8.8.8", "not-a-host", "192.168.0.30"} {
		route.lanIP = ip
		if (route.validate("https://gva.example.org") == nil) != (ip == "192.168.0.30") {
			t.Fatalf("unsafe listener accepted or private IP failed: %q", ip)
		}
	}
}

func TestManagedVPNAcceptsIPTLSWithoutSNI(t *testing.T) {
	app := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "" {
			t.Error("unexpected SNI")
		}
		w.WriteHeader(204)
	}))
	defer app.Close()
	incoming, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer incoming.Close()
	go acceptRelay(context.Background(), incoming.(*net.TCPListener), app.Listener.Addr().String(), true)
	resp, err := app.Client().Get("https://" + incoming.Addr().String() + "/site/v17/health")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("unexpected status %d", resp.StatusCode)
	}
}

func TestSplitDNSSiteUsesOnlyFixedLANApp(t *testing.T) {
	app := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "example.com" || r.URL.Path != "/login" {
			t.Error("unexpected site TLS request")
		}
		w.WriteHeader(204)
	}))
	defer app.Close()
	c, _ := connectForTest(t, app, t.TempDir())
	const issuer = "https://auth.example.org/realms/gva-local"
	c.routes = routes{issuer: "127.0.0.1:1", trustedIssuer: issuer, lanBind: "127.0.0.1:17444", lanApp: app.Listener.Addr().String()}
	c.credential.SiteAccess = &sitevpn.Access{Version: 1, Issuer: issuer, RemoteOrigin: "https://example.com", LocalOrigin: "http://192.168.0.30:17000", ExpiresAt: time.Now().Add(time.Hour)}
	c.rotateAccessLocked()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go c.serveLAN(ln)
	trust := x509.NewCertPool()
	trust.AddCert(app.Certificate())
	transport := &http.Transport{TLSClientConfig: &tls.Config{ServerName: "example.com", RootCAs: trust}}
	defer transport.CloseIdleConnections()
	resp, err := (&http.Client{Transport: transport, Timeout: 2 * time.Second}).Get("https://" + ln.Addr().String() + "/login")
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != 204 {
		t.Fatalf("did not reach fixed LAN target %d", resp.StatusCode)
	}
}
