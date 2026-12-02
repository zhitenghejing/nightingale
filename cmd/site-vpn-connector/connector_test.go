package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

const testToken = "test-enrollment-code_00000000000000000"

func issueTestCredential(t *testing.T, siteID string, request string, expiry time.Time) credential {
	t.Helper()
	block, _ := pem.Decode([]byte(request))
	if block == nil {
		t.Fatal("missing CSR")
	}
	csr, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || csr.CheckSignature() != nil {
		t.Fatal("invalid CSR")
	}
	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now().Round(time.Second)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "test VPN CA"}, NotBefore: now.Add(-time.Hour),
		NotAfter: now.Add(180 * 24 * time.Hour), IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	caDER, err := x509.CreateCertificate(rand.Reader, ca, ca, caKey.Public(), caKey)
	if err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: siteID}, NotBefore: now.Add(-time.Minute),
		NotAfter: expiry, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, csr.PublicKey, caKey)
	if err != nil {
		t.Fatal(err)
	}
	return credential{SiteID: siteID, RemoteHost: "vpn.example.org", RemotePort: 1194, Protocol: "udp",
		ServerName: "vpn.example.org", TunnelAddress: "10.253.17.10", RenewalToken: testToken,
		CAPEM:          string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})),
		CertificatePEM: string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER})), ExpiresAt: expiry}
}

func TestPairViaPrivateSocketPersistsKeyAndRenewal(t *testing.T) {
	now := time.Now().Round(time.Second)
	var renewed atomic.Bool
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := map[string]string{}
		if json.NewDecoder(r.Body).Decode(&fields) != nil || fields["csrPem"] == "" {
			w.WriteHeader(http.StatusBadRequest)
			t.Error("unexpected enrollment fields")
			return
		}
		siteID, expiry := "site-a", now.Add(2*24*time.Hour)
		switch r.URL.Path {
		case "/api/site-vpn/enroll":
			if fields["code"] == testToken+"other" && fields["expectedSiteId"] != "site-a" {
				t.Error("re-pair must bind the request to the existing site")
			}
			if fields["code"] == testToken+"other" {
				siteID = "site-b"
			} else if fields["code"] != testToken {
				w.WriteHeader(http.StatusForbidden)
				return
			}
		case "/api/site-vpn/renew":
			if _, hasExpectedSite := fields["expectedSiteId"]; hasExpectedSite {
				t.Error("renewal should infer the site from its token")
			}
			if fields["renewalToken"] != testToken {
				w.WriteHeader(http.StatusForbidden)
				return
			}
			renewed.Store(true)
			expiry = now.Add(90 * 24 * time.Hour)
		default:
			w.WriteHeader(http.StatusNotFound)
			return
		}
		credentials := issueTestCredential(t, siteID, fields["csrPem"], expiry)
		if r.URL.Path == "/api/site-vpn/renew" {
			credentials.RenewalToken = ""
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": credentials})
	}))
	defer service.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "gva-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: service.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := newConnector(connectorSettings{origin: service.URL, target: "nightingale:9443", directory: dir, port: "8443", caFile: ca})
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(dir, "control.sock")
	ln, err := controlListener(socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: c.control()}
	defer server.Close()
	go server.Serve(ln)
	ctx := context.Background()
	status, err := sitevpn.Call(ctx, socket, nil)
	if err != nil || !status.Enabled || status.State != "unpaired" {
		t.Fatalf("initial status %v %v", status, err)
	}
	if _, err := sitevpn.Call(ctx, socket, &sitevpn.PairRequest{Code: strings.Repeat("x", 32)}); err == nil {
		t.Fatal("unexpected enrollment success")
	}
	status, err = sitevpn.Call(ctx, socket, &sitevpn.PairRequest{Code: testToken})
	if err != nil || status.SiteID != "site-a" || status.ExpiresAt == "" {
		t.Fatalf("pair status %v %v", status, err)
	}
	if _, err := sitevpn.Call(ctx, socket, &sitevpn.PairRequest{Code: testToken + "other"}); err == nil || err.Error() != "site_mismatch" {
		t.Fatalf("unexpected cross-site re-pair result %v", err)
	}
	for _, name := range []string{privateKeyName, credentialName, "control.sock"} {
		info, err := os.Stat(filepath.Join(dir, name))
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("expected private %s: %v", name, err)
		}
	}
	reopened, err := newConnector(connectorSettings{origin: service.URL, target: "nightingale:9443", directory: dir, port: "8443", caFile: ca})
	if err != nil {
		t.Fatal(err)
	}
	old, key, _ := reopened.snapshot()
	profile, err := vpnProfile(old, key)
	if err != nil || !strings.Contains(string(profile), "route-nopull\n") ||
		!strings.Contains(string(profile), "verify-x509-name vpn.example.org name\n") ||
		!strings.Contains(string(profile), "dev n9evpn0\n") {
		t.Fatalf("expected fixed client profile, error %v", err)
	}
	reopened.renew(ctx)
	current, _, _ := reopened.snapshot()
	if !renewed.Load() || current.RenewalToken != testToken || !current.ExpiresAt.After(old.ExpiresAt) {
		t.Fatal("certificate renewal was not persisted")
	}
	current.RemoteHost = "vpn.example.org\nscript-security 3"
	if current.validate(key, now, true) == nil {
		t.Fatal("accepted OpenVPN directive injection")
	}
	current.RemoteHost = old.RemoteHost
	current.CAPEM += "\n</ca>\nscript-security 3"
	if current.validate(key, now, true) == nil {
		t.Fatal("accepted a PEM trailer")
	}
}

func TestEnrollmentNeverFollowsRedirect(t *testing.T) {
	var followed atomic.Bool
	target := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		followed.Store(true)
		w.WriteHeader(http.StatusOK)
	}))
	defer target.Close()
	const siteID = "01785846-a30a-4a3a-bfed-e81c004899de"
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fields := map[string]string{}
		if json.NewDecoder(r.Body).Decode(&fields) != nil || fields["expectedSiteId"] != siteID {
			t.Error("configured site must be bound on the first request")
		}
		http.Redirect(w, r, target.URL, http.StatusTemporaryRedirect)
	}))
	defer origin.Close()
	dir := t.TempDir()
	ca := filepath.Join(dir, "gva-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := newConnector(connectorSettings{origin: origin.URL, target: "nightingale:9443", directory: dir, port: "8443", caFile: ca, siteID: siteID})
	if err != nil {
		t.Fatal(err)
	}
	if reason := c.pair(context.Background(), testToken); reason != "enrollment_rejected" || followed.Load() {
		t.Fatalf("redirect attempt returned %s, forwarded %t", reason, followed.Load())
	}
}

func TestManagementAndRawTCPRelay(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "management.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	go func() {
		for _, lines := range []string{"1,CONNECTED,SUCCESS,10.253.17.10,peer\nEND\n",
			"1,CONNECTED,SUCCESS,10.253.17.10,peer\n2,RECONNECTING,tls-error,,\nEND\n"} {
			conn, err := ln.Accept()
			if err != nil {
				return
			}
			_, _ = fmt.Fprint(conn, lines)
			buf := make([]byte, 64)
			_, _ = conn.Read(buf)
			_ = conn.Close()
		}
	}()
	if !managementConnected(socket, "10.253.17.10") || managementConnected(socket, "10.253.17.10") {
		t.Fatal("management state did not track current connectivity")
	}
	upstream, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer upstream.Close()
	incoming, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer incoming.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go acceptRelay(ctx, incoming.(*net.TCPListener), upstream.Addr().String())
	go func() {
		conn, err := upstream.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		data, _ := io.ReadAll(conn)
		_, _ = conn.Write(data)
	}()
	conn, err := net.Dial("tcp", incoming.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(2 * time.Second))
	expected := "\x00\x16\x03\x01 end-to-end TLS bytes \xff"
	_, _ = conn.Write([]byte(expected))
	_ = conn.(*net.TCPConn).CloseWrite()
	actual, err := io.ReadAll(conn)
	if err != nil || string(actual) != expected {
		t.Fatalf("relay altered bytes or did not close: %v", err)
	}
}
