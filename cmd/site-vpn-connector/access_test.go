package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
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

func connectForTest(t *testing.T, service *httptest.Server, dir string) (*connector, string) {
	t.Helper()
	ca := filepath.Join(dir, "gva-test-ca.crt")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: service.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := newConnector(connectorSettings{origin: service.URL, directory: dir, port: "8443", caFile: ca})
	if err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(t.TempDir(), "c.sock")
	ln, err := controlListener(socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: c.control()}
	go func() { _ = server.Serve(ln) }()
	t.Cleanup(func() { _ = server.Close() })
	return c, socket
}

func TestEnrollmentSendsIndependentSigningRequests(t *testing.T) {
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var f map[string]string
		if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
			t.Error(err)
			w.WriteHeader(400)
			return
		}
		keys := map[string]bool{}
		for _, field := range []string{"csrPem", "agentCsrPem", "ingressCsrPem"} {
			block, rest := pem.Decode([]byte(f[field]))
			if block == nil || len(rest) != 0 || block.Type != "CERTIFICATE REQUEST" {
				t.Errorf("missing signing request %s", field)
				w.WriteHeader(400)
				return
			}
			csr, err := x509.ParseCertificateRequest(block.Bytes)
			if err != nil || csr.CheckSignature() != nil {
				t.Errorf("invalid signature %s", field)
				w.WriteHeader(400)
				return
			}
			key, ok := csr.PublicKey.(*ecdsa.PublicKey)
			if !ok || key.Curve != elliptic.P256() || keys[string(csr.RawSubjectPublicKeyInfo)] {
				t.Errorf("reused or unsupported key %s", field)
				w.WriteHeader(400)
				return
			}
			keys[string(csr.RawSubjectPublicKeyInfo)] = true
		}
		for _, v := range f {
			if strings.Contains(v, "PRIVATE KEY") {
				t.Error("private key sent to GVA")
			}
		}
		// Existing VPN-only servers may omit siteAccess.
		value := issueTestCredential(t, "vpn-legacy", f["csrPem"], time.Now().Truncate(time.Second).Add(30*24*time.Hour))
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": value})
	}))
	defer service.Close()
	_, socket := connectForTest(t, service, t.TempDir())
	st, err := sitevpn.Call(context.Background(), socket, &sitevpn.PairRequest{Code: testSiteCode(service.URL)})
	if err == nil || err.Error() != "enrollment_rejected" || st.SiteID != "" {
		t.Fatalf("accepted response without business credentials: %v", err)
	}
}

const businessID = "ea6d0a98-26c1-4434-8a4c-bb093863e108"

type testAuthority struct {
	ca  *x509.Certificate
	key *ecdsa.PrivateKey
	pem string
}

func fiveYearRoot(t *testing.T, expiry time.Time) *testAuthority {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "Test site root"}, NotBefore: expiry.AddDate(-5, 0, 0), NotAfter: expiry, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	raw, err := x509.CreateCertificate(rand.Reader, ca, ca, key.Public(), key)
	if err != nil {
		t.Fatal(err)
	}
	return &testAuthority{ca, key, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}))}
}

func accessLeaf(t *testing.T, csr, cn string, expiry time.Time, ingress bool, root *testAuthority) (string, string) {
	t.Helper()
	block, _ := pem.Decode([]byte(csr))
	if block == nil {
		t.Fatal("empty CSR")
	}
	request, err := x509.ParseCertificateRequest(block.Bytes)
	if err != nil || request.CheckSignature() != nil {
		t.Fatal("bad CSR")
	}
	now := time.Now().Add(-time.Minute)
	if !now.Before(expiry) {
		now = expiry.Add(-time.Hour)
	}
	if root == nil {
		root = fiveYearRoot(t, time.Now().AddDate(5, 0, -1))
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), Subject: pkix.Name{CommonName: cn}, NotBefore: now, NotAfter: expiry, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}}
	if ingress {
		leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}
		leaf.IPAddresses = []net.IP{net.ParseIP("10.253.17.10")}
		leaf.DNSNames = []string{"site.example.org"}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, root.ca, request.PublicKey, root.key)
	if err != nil {
		t.Fatal(err)
	}
	encode := func(b []byte) string { return string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: b})) }
	return root.pem, encode(der)
}

func siteProfile(t *testing.T, f map[string]string, expiry time.Time, root *testAuthority) map[string]any {
	t.Helper()
	agentCA, agent := accessLeaf(t, f["agentCsrPem"], "gva-agent-"+businessID, expiry, false, nil)
	ingressCA, ingress := accessLeaf(t, f["ingressCsrPem"], "n9e-"+businessID, expiry, true, root)
	return map[string]any{
		"version": 1, "siteId": businessID, "tenantId": "1d2f6422-4a3f-497b-a333-a9b53939e543", "siteName": "Test site",
		"localOrigin": "http://192.168.0.30:17000", "remoteOrigin": "https://site.example.org", "controlOrigin": "https://control.example.org:30445",
		"controlCaPem": agentCA, "agentCertPem": agent, "ingressCaPem": ingressCA, "ingressCertPem": ingress,
		"issuer":     "https://auth.example.org/realms/gva-local",
		"gatewayKey": base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{42}, 32)), "expiresAt": expiry,
	}
}

func TestPairedAccessIsPrivateAndRenewsTogether(t *testing.T) {
	var attempts atomic.Int32
	var originalKeys [2][]byte
	now := time.Now().UTC().Truncate(time.Second)
	root := fiveYearRoot(t, now.Add(85*24*time.Hour))
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var f map[string]string
		if err := json.NewDecoder(r.Body).Decode(&f); err != nil {
			t.Error(err)
			return
		}
		n := attempts.Add(1)
		for i, name := range []string{"agentCsrPem", "ingressCsrPem"} {
			block, _ := pem.Decode([]byte(f[name]))
			if block == nil {
				t.Error("missing CSR")
				return
			}
			req, err := x509.ParseCertificateRequest(block.Bytes)
			if err != nil || req.CheckSignature() != nil {
				t.Error("bad CSR")
				return
			}
			if n == 1 {
				originalKeys[i] = req.RawSubjectPublicKeyInfo
			} else if !bytes.Equal(originalKeys[i], req.RawSubjectPublicKeyInfo) {
				t.Error("renewal changed site keys")
			}
		}
		vpn := issueTestCredential(t, "vpn-a", f["csrPem"], now.Add(90*24*time.Hour))
		expiry := now.Add(80 * 24 * time.Hour)
		if n == 1 {
			expiry = now.Add(7 * 24 * time.Hour)
		}
		access := siteProfile(t, f, expiry, root)
		if n == 1 {
			// Old GVA responses may contain credentials. They must be ignored.
			access["clientId"], access["clientSecret"] = "old-client", "old-secret"
			access["lanClientId"], access["lanClientSecret"] = "old-lan", "old-lan-secret"
		}
		if n == 2 {
			access = nil
		}
		if n == 3 {
			access["tenantId"] = "96b7de28-d3ce-4c3e-af34-17d9979dec33"
		}
		if n == 4 {
			access["remoteOrigin"] = "https://wrong.example.org"
		}
		if n == 5 {
			access["agentCertPem"] = access["ingressCertPem"]
		}
		if n == 6 {
			access = siteProfile(t, f, expiry, nil)
		}
		data := struct {
			credential
			Access   map[string]any `json:"siteAccess,omitempty"`
			WrongKey string         `json:"agentKeyPem"`
		}{vpn, access, "injected"}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer service.Close()
	dir := t.TempDir()
	_, socket := connectForTest(t, service, dir)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	st, err := sitevpn.Call(ctx, socket, &sitevpn.PairRequest{Code: testSiteCode(service.URL)})
	if err != nil || st.Access == nil || st.Access.SiteID != businessID || st.SiteID != "vpn-a" {
		t.Fatalf("access status missing, err %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(dir, credentialName)); err != nil || bytes.Contains(raw, []byte("old-secret")) || bytes.Contains(raw, []byte("old-lan-secret")) {
		t.Fatal("legacy SSO material persisted")
	}
	if st.Access.IngressCAState != "renew" || st.Access.IngressCAExpiresAt != root.ca.NotAfter.Format(time.RFC3339) {
		t.Fatal("no advance warning before root expiry")
	}
	if b, _ := json.Marshal(st); bytes.Contains(b, []byte("private-")) || bytes.Contains(b, []byte("BEGIN")) || bytes.Contains(b, []byte("gatewayKey")) {
		t.Fatal("secrets in public status")
	}
	inst, err := sitevpn.ReadInstallation(ctx, socket)
	if err != nil || inst == nil || inst.Access.SiteID != businessID || inst.Revision == "" {
		t.Fatalf("no active installation: %v", err)
	}
	if full, changed, err := sitevpn.PollInstallation(ctx, socket, inst.Revision); err != nil || full != nil || changed {
		t.Fatal("unchanged polling should not send private key material")
	}
	if _, err := tls.X509KeyPair([]byte(inst.Access.AgentCertPEM), []byte(inst.AgentKeyPEM)); err != nil {
		t.Fatal("agent key mismatch")
	}
	if _, err := tls.X509KeyPair([]byte(inst.Access.IngressCertPEM), []byte(inst.IngressKeyPEM)); err != nil {
		t.Fatal("ingress key mismatch")
	}
	if info, err := os.Stat(filepath.Join(dir, credentialName)); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("unsafe credential mode")
	}
	c, socket := connectForTest(t, service, dir)
	for range 5 {
		c.renew(ctx)
		cur, err := sitevpn.ReadInstallation(ctx, socket)
		if err != nil || cur == nil || cur.Revision != inst.Revision || c.appliedStatus().Problem != "renewal_failed" {
			t.Fatalf("invalid site profile replaced installed credentials at request %d", attempts.Load())
		}
	}
	c.renew(ctx)
	cur, err := sitevpn.ReadInstallation(ctx, socket)
	if err != nil || cur == nil || cur.Revision == inst.Revision || cur.AgentKeyPEM != inst.AgentKeyPEM || cur.IngressKeyPEM != inst.IngressKeyPEM || attempts.Load() != 7 {
		t.Fatal("renewal did not reuse the original keys")
	}
	go c.supervise(ctx)
	for _, enabled := range []bool{false, true} {
		if _, err := sitevpn.SetEnabled(ctx, socket, enabled); err != nil {
			t.Fatal(err)
		}
		active, err := sitevpn.ReadInstallation(ctx, socket)
		if err != nil || (active != nil) != enabled {
			t.Fatalf("activation mismatch %v %v", enabled, err)
		}
	}
	if _, err := sitevpn.Delete(ctx, socket); err != nil {
		t.Fatal(err)
	}
	if active, err := sitevpn.ReadInstallation(ctx, socket); err != nil || active != nil {
		t.Fatal("private keys retained after deletion")
	}
	if _, err := os.Stat(filepath.Join(dir, credentialName)); !os.IsNotExist(err) {
		t.Fatal("credentials retained after deletion")
	}
}

func TestCompanionChannelsRequireIndependentSecrets(t *testing.T) {
	var attempts atomic.Int32
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var f map[string]string
		if json.NewDecoder(r.Body).Decode(&f) != nil {
			t.Error("invalid request")
			return
		}
		expiry := time.Now().Truncate(time.Second).Add(30 * 24 * time.Hour)
		v := issueTestCredential(t, "vpn-tenant", f["csrPem"], expiry)
		a := siteProfile(t, f, expiry, nil)
		a["mobileKey"] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{54}, 32))
		a["notifyKey"] = base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{56}, 32))
		switch attempts.Add(1) {
		case 1:
			a["mobileKey"] = a["gatewayKey"]
		case 2:
			a["notifyKey"] = a["mobileKey"]
		case 3:
			a["notifyKey"] = "invalid"
		}
		data := struct {
			credential
			Access map[string]any `json:"siteAccess"`
		}{v, a}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer service.Close()
	c, socket := connectForTest(t, service, t.TempDir())
	for range 3 {
		if _, err := sitevpn.Call(context.Background(), socket, &sitevpn.PairRequest{Code: testSiteCode(service.URL)}); err == nil || c.installed() != nil {
			t.Fatal("invalid channel accepted")
		}
	}
	if _, err := sitevpn.Call(context.Background(), socket, &sitevpn.PairRequest{Code: testSiteCode(service.URL)}); err != nil {
		t.Fatal(err)
	}
	inst := c.installed()
	if inst == nil || inst.Access.MobileKey == "" || inst.Access.NotifyKey == "" || inst.GVAOrigin != service.URL {
		t.Error("channel configuration missing")
	}
}

func TestExpiredInstallationRootRequiresFreshPairing(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	expired := fiveYearRoot(t, now.Add(-time.Hour))
	short := fiveYearRoot(t, now.Add(time.Hour))
	replacement := fiveYearRoot(t, now.AddDate(5, 0, -1))
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var f map[string]string
		if json.NewDecoder(r.Body).Decode(&f) != nil {
			t.Error("invalid request")
			return
		}
		root, expiry := replacement, now.Add(60*24*time.Hour)
		switch f["code"] {
		case testToken + "expired":
			root, expiry = expired, expired.ca.NotAfter
		case "B" + testSiteCode("https://" + r.Host)[1:]:
			root = short
		}
		vpn := issueTestCredential(t, "vpn-a", f["csrPem"], now.Add(90*24*time.Hour))
		data := struct {
			credential
			Access map[string]any `json:"siteAccess"`
		}{vpn, siteProfile(t, f, expiry, root)}
		_ = json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer service.Close()
	ctx := context.Background()
	dir := t.TempDir()
	c, _ := connectForTest(t, service, dir)
	key, err := readOrCreateKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	// Seed a formerly valid on-disk installation, without changing the clock.
	prior, problem := c.requestCredential(ctx, service.URL, "enroll", testToken+"expired", key)
	if problem != "" || !prior.validAccess(key, now.Add(-90*time.Minute), true) {
		t.Fatal("bad expired fixture")
	}
	if err := c.publish(prior, key); err != nil {
		t.Fatal(err)
	}
	c, socket := connectForTest(t, service, dir)
	st, err := sitevpn.Call(ctx, socket, nil)
	if err != nil || st.Access == nil || st.Access.State != "expired" || st.Access.IngressCAState != "expired" || c.installed() != nil {
		t.Fatal("expired site was active")
	}
	c.renew(ctx)
	saved, _, _ := c.snapshot()
	if c.appliedStatus().Problem != "certificate_expired" || c.installed() != nil || saved.AgentKeyPEM != prior.AgentKeyPEM || saved.IngressKeyPEM != prior.IngressKeyPEM || saved.SiteAccess.IngressCAPEM != expired.pem {
		t.Fatal("automatic renewal silently replaced the installation trust root")
	}
	if _, err := sitevpn.Call(ctx, socket, &sitevpn.PairRequest{Code: "B" + testSiteCode(service.URL)[1:]}); err == nil {
		t.Fatal("leaf outlives installation root")
	}
	fresh, err := sitevpn.Call(ctx, socket, &sitevpn.PairRequest{Code: testSiteCode(service.URL)})
	active := c.installed()
	if err != nil || fresh.Access == nil || active == nil || active.Access.IngressCAPEM != replacement.pem || active.AgentKeyPEM != prior.AgentKeyPEM || active.IngressKeyPEM != prior.IngressKeyPEM ||
		fresh.Access.IngressCAFingerprint == st.Access.IngressCAFingerprint || fresh.Access.IngressCAState != "" {
		t.Fatal("fresh enrollment did not recover expired installation")
	}
}
