package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

func TestVPNRouteConstraints(t *testing.T) {
	a := sitevpn.Access{VPNSubnet: "10.10.12.0/24", ControlTarget: "10.10.12.1:1", IssuerTarget: "10.10.12.1:65535"}
	const client = "10.10.12.2"
	if !validVPNRoutes(a, client) || !validVPNRoutes(sitevpn.Access{}, client) {
		t.Fatal("valid route rejected")
	}
	for _, ip := range []string{"10.10.12.0", "10.10.12.1", "10.10.12.255", "10.10.13.2"} {
		if validVPNRoutes(a, ip) {
			t.Errorf("accepted client %s", ip)
		}
	}
	for _, subnet := range []string{"", "10.10.0.0/15", "10.10.12.0/30", "10.10.12.3/24", "::/24", "8.8.8.0/24"} {
		v := a
		v.VPNSubnet = subnet
		if validVPNRoutes(v, client) {
			t.Errorf("accepted subnet %s", subnet)
		}
	}
	for _, target := range []string{"", "localhost:1", "10.10.12.1:0", "10.10.12.1:01", "10.10.12.1:65536", "10.10.12.2:1", "10.10.11.1:1", a.IssuerTarget} {
		v := a
		v.ControlTarget = target
		if validVPNRoutes(v, client) {
			t.Errorf("accepted target %s", target)
		}
	}
}

const (
	currentIssuer = "https://auth.zhiteng.net/realms/gva"
	retiredIssuer = "https://auth.ztservice.cn:2443/realms/gva"
)

func TestProductionIssuerConstraints(t *testing.T) {
	for _, issuer := range []string{currentIssuer, "https://auth.example.test/realms/gva-local", "https://test.invalid:8443/nested/realms/gva-local"} {
		if !issuerURL(issuer) || (routes{trustedIssuer: issuer}).validate("") != nil {
			t.Errorf("rejected permitted issuer %q", issuer)
		}
	}
	for _, issuer := range []string{
		retiredIssuer, "https://auth.ztservice.cn/realms/gva",
		"https://auth.zhiteng.net:443/realms/gva", "https://auth.zhiteng.net:2443/realms/gva",
		"https://auth.zhiteng.net.evil.invalid/realms/gva", "https://AUTH.zhiteng.net/realms/gva",
		"https://user@auth.zhiteng.net/realms/gva", "https://auth.zhiteng.net./realms/gva",
		"https://auth.zhiteng.net/nested/realms/gva", "https://auth.zhiteng.net/realms/other",
		"http://auth.zhiteng.net/realms/gva", "https://auth.zhiteng.net/realms/%67va",
		"https://127.0.0.1/realms/gva-local", "https://auth.zhiteng.net//realms/gva-local",
		currentIssuer + "/", currentIssuer + "?extra=1", currentIssuer + "#fragment", currentIssuer + "2",
	} {
		if issuerURL(issuer) || (routes{trustedIssuer: issuer}).validate("") == nil {
			t.Errorf("accepted unexpected issuer %q", issuer)
		}
	}
}

func TestRetiredIssuerBeforeKeyCreation(t *testing.T) {
	dir := t.TempDir()
	raw, err := json.Marshal(credential{GVAOrigin: "https://example.test", SiteAccess: &sitevpn.Access{Issuer: retiredIssuer}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, credentialName)
	if err = os.WriteFile(path, raw, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = newConnector(connectorSettings{directory: dir, port: "8443"}); err == nil {
		t.Fatal("retired issuer accepted")
	}
	if _, err = os.Stat(filepath.Join(dir, privateKeyName)); !os.IsNotExist(err) {
		t.Fatal("created a key before rejecting stored issuer")
	}
	if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, raw) {
		t.Fatal("rewrote old pairing")
	}
}

func TestAutomaticPairUpgrade(t *testing.T) {
	for _, issuer := range []string{
		"https://auth.example.org/realms/gva-local",
		currentIssuer,
	} {
		t.Run(issuer, func(t *testing.T) { testAutomaticPairUpgrade(t, issuer) })
	}
}

func testAutomaticPairUpgrade(t *testing.T, issuer string) {
	dir := t.TempDir()
	ctx := context.Background()
	root := fiveYearRoot(t, time.Now().AddDate(1, 0, 0))
	var retired atomic.Bool
	service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var f map[string]string
		if r.Method != "POST" || json.NewDecoder(r.Body).Decode(&f) != nil {
			t.Error("unexpected pairing payload")
			return
		}
		expected, hasExpected := f["expectedSiteId"]
		originalCode := testSiteCode("https://" + r.Host)
		freshCode := "C" + originalCode[1:]
		if f["code"] != "" && f["code"] != testToken && f["code"] != freshCode {
			if len(f) != 5 || expected != "vpn-a" {
				t.Error("missing previous VPN site ID")
				return
			}
		} else if hasExpected || len(f) != 4 {
			t.Error("unexpected site constraint")
			return
		}
		expiry := time.Now().UTC().Truncate(time.Second).Add(72 * time.Hour)
		v := issueTestCredential(t, "vpn-a", f["csrPem"], expiry)
		var a map[string]any
		if f["code"] != testToken {
			switch r.URL.Path {
			case "/api/site-vpn/enroll":
				if f["code"] == "B"+originalCode[1:] {
					v = issueTestCredential(t, "vpn-b", f["csrPem"], expiry)
				} else if f["code"] != originalCode && f["code"] != freshCode && f["code"] != "D"+originalCode[1:] {
					t.Error("code changed")
					return
				}
			case "/api/site-vpn/renew":
				if f["renewalToken"] != testToken {
					t.Error("missing renewal")
					return
				}
			default:
				t.Error("unexpected URL")
				return
			}
			a = siteProfile(t, f, expiry, root)
			a["issuer"] = issuer
			if retired.Load() {
				a["issuer"] = retiredIssuer
			}
			a["vpnSubnet"] = "10.253.17.0/24"
			a["controlTarget"] = "10.253.17.1:443"
			a["issuerTarget"] = "10.253.17.1:444"
			if f["renewalToken"] != "" {
				a["issuerTarget"] = "10.253.17.1:445"
			}
		}
		data := struct {
			credential
			Access map[string]any `json:"siteAccess,omitempty"`
		}{v, a}
		json.NewEncoder(w).Encode(map[string]any{"code": 0, "data": data})
	}))
	defer service.Close()
	settings := connectorSettings{directory: dir, port: "8443", target: "app:9443"}
	open := func() *connector {
		c, err := newConnector(settings)
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	req := sitevpn.PairRequest{Code: testSiteCode(service.URL)}
	if open().pair(ctx, req) != "gva_unavailable" {
		t.Fatal("loopback without CA")
	}
	settings.caFile = filepath.Join(dir, "ca.pem")
	if err := os.WriteFile(settings.caFile, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: service.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	fresh := settings
	fresh.directory = t.TempDir()
	initial, err := newConnector(fresh)
	if err != nil {
		t.Fatal(err)
	}
	if issuer == currentIssuer {
		retired.Store(true)
		if initial.pair(ctx, sitevpn.PairRequest{Code: "C" + req.Code[1:]}) != "enrollment_rejected" || initial.installed() != nil {
			t.Fatal("accepted retired enrollment")
		}
		if _, err := os.Stat(filepath.Join(fresh.directory, credentialName)); !os.IsNotExist(err) {
			t.Fatal("published retired enrollment")
		}
		retired.Store(false)
	}
	if problem := initial.pair(ctx, sitevpn.PairRequest{Code: "C" + req.Code[1:]}); problem != "" {
		t.Fatalf("fresh enrollment failed: %s", problem)
	}
	if inst := initial.installed(); inst == nil || inst.Access.Issuer != issuer {
		t.Fatal("fresh enrollment did not preserve issuer")
	}
	c := open()
	if c.pair(ctx, sitevpn.PairRequest{Code: req.Code, GVAOrigin: "https://other.example.org"}) != "origin_locked" {
		t.Fatal("cross-origin override")
	}
	if c.pair(ctx, sitevpn.PairRequest{Code: testToken, GVAOrigin: service.URL}) != "invalid_code" {
		t.Fatal("accepted a legacy code with an explicit origin")
	}
	// Simulate a VPN-only installation persisted before the upgrade.
	key, err := readOrCreateKey(dir)
	if err != nil {
		t.Fatal(err)
	}
	prior, problem := c.requestCredential(ctx, service.URL, "enroll", testToken, key)
	if problem != "" || c.publish(prior, key) != nil || c.installed() != nil {
		t.Fatal("failed to seed existing VPN credentials")
	}
	var current *vpnSession
	if c.applyEnabled(&current, false) != "" {
		t.Fatal("disable failed")
	}
	if c.pair(ctx, sitevpn.PairRequest{Code: testSiteCode("https://other.example.org")}) != "origin_locked" || c.appliedStatus().Enabled {
		t.Fatal("saved origin changed")
	}
	if problem := c.pair(ctx, req); problem != "" {
		t.Fatal(problem)
	}
	c = open()
	if !c.appliedStatus().Enabled || c.installed() == nil || c.installed().Access.ControlTarget != "10.253.17.1:443" {
		t.Fatal("upgrade not persisted")
	}
	if c.appliedStatus().SiteName != "Test site" {
		t.Fatal("paired site name missing after restart")
	}
	before := c.installed()
	if problem := c.pair(ctx, sitevpn.PairRequest{Code: "B" + req.Code[1:]}); problem != "site_mismatch" || open().installed().Revision != before.Revision {
		t.Fatal("wrong VPN site replaced existing pairing")
	}
	if problem := c.pair(ctx, sitevpn.PairRequest{Code: "D" + req.Code[1:]}); problem != "" {
		t.Fatal(problem)
	}
	c = open()
	after := c.installed()
	if after == nil || after.AgentKeyPEM != before.AgentKeyPEM || after.IngressKeyPEM != before.IngressKeyPEM {
		t.Fatal("same-site pairing rotated business keys")
	}
	for _, route := range []string{sitevpn.Control, sitevpn.Issuer} {
		if _, err := c.dialSite(ctx, route, c.installed().Access); err == nil || err.Error() != "VPN route unavailable" {
			t.Fatal("disconnected route did not fail closed")
		}
	}
	if issuer == currentIssuer {
		path := filepath.Join(dir, credentialName)
		raw, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		retired.Store(true)
		c.renew(ctx)
		if c.appliedStatus().Problem != "renewal_failed" {
			t.Fatal("retired renewal not rejected")
		}
		if b, err := os.ReadFile(path); err != nil || !bytes.Equal(b, raw) {
			t.Fatal("rejected renewal changed persisted pairing")
		}
		retired.Store(false)
		legacy := settings
		legacy.directory = t.TempDir()
		keyBytes, err := os.ReadFile(filepath.Join(dir, privateKeyName))
		if err != nil {
			t.Fatal(err)
		}
		if err = os.WriteFile(filepath.Join(legacy.directory, privateKeyName), keyBytes, 0600); err != nil {
			t.Fatal(err)
		}
		old := bytes.ReplaceAll(raw, []byte(currentIssuer), []byte(retiredIssuer))
		if bytes.Equal(raw, old) {
			t.Fatal("fixture lacks issuer")
		}
		if err = os.WriteFile(filepath.Join(legacy.directory, credentialName), old, 0600); err != nil {
			t.Fatal(err)
		}
		for _, pin := range []string{"", currentIssuer, retiredIssuer} {
			legacy.routes.trustedIssuer = pin
			if _, err = newConnector(legacy); err == nil {
				t.Fatal("reopened retired pairing")
			}
		}
		for file, want := range map[string][]byte{privateKeyName: keyBytes, credentialName: old} {
			b, err := os.ReadFile(filepath.Join(legacy.directory, file))
			if err != nil || !bytes.Equal(b, want) {
				t.Fatal("retired pairing changed")
			}
		}
		c = open()
	}
	c.renew(ctx)
	if open().installed().Access.IssuerTarget != "10.253.17.1:445" {
		t.Fatal("renewal route not applied")
	}
}
