package siteaccess

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"io"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/BurntSushi/toml"
	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/oidcx"
	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
	"github.com/gin-gonic/gin"
	"github.com/golang-jwt/jwt"
)

type authority struct {
	ca  *x509.Certificate
	key *ecdsa.PrivateKey
	pem string
}

func makeAuthority(t *testing.T) authority {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: randomToken()}, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(24 * time.Hour)}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, k.Public(), k)
	if err != nil {
		t.Fatal(err)
	}
	return authority{ca, k, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))}
}

func (a authority) leaf(t *testing.T, name string, client bool) (cert, key string, pair tls.Certificate) {
	t.Helper()
	k, _ := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	leaf := &x509.Certificate{SerialNumber: big.NewInt(time.Now().UnixNano()), Subject: pkix.Name{CommonName: name}, DNSNames: []string{name}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, NotBefore: time.Now().Add(-time.Minute), NotAfter: time.Now().Add(time.Hour)}
	if client {
		leaf.ExtKeyUsage = []x509.ExtKeyUsage{x509.ExtKeyUsageClientAuth}
	}
	der, err := x509.CreateCertificate(rand.Reader, leaf, a.ca, k.Public(), a.key)
	if err != nil {
		t.Fatal(err)
	}
	priv, _ := x509.MarshalECPrivateKey(k)
	cert = string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	key = string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: priv}))
	pair, err = tls.X509KeyPair([]byte(cert), []byte(key))
	if err != nil {
		t.Fatal(err)
	}
	return
}

func TestConnectorHotActivationWithMutualTLSAndLANSSO(t *testing.T) {
	s, snapshot, _ := fixture(t)
	auth, control, ingress := makeAuthority(t), makeAuthority(t), makeAuthority(t)
	issuer := "https://auth.example.test/realms/gva-local"
	snapshot.SiteID = "new-site"
	snapshot.People = []Person{{ID: "employee", Issuer: issuer, Subject: "approved", Kind: "employee", Active: true, Name: "Employee"}}
	snapshot.Grants = nil
	// A roster entry must never take over a local emergency identity.
	const rescueID = 9001
	if err := s.db.Create(&models.User{Id: rescueID, Username: "local-rescue", Belong: "local"}).Error; err != nil {
		t.Fatal(err)
	}
	snapshot.People = append(snapshot.People, Person{ID: "untrusted", Issuer: issuer, Subject: "conflict", Kind: "employee", LocalUsername: "local-rescue", Active: true})
	key := func(b byte) string { return base64.RawURLEncoding.EncodeToString(bytes.Repeat([]byte{b}, 32)) }
	inst := sitevpn.Installation{Revision: strings.Repeat("a", 64), GVAOrigin: "https://gva.example.test", Access: sitevpn.Access{
		Version: 1, SiteID: snapshot.SiteID, TenantID: snapshot.TenantID, SiteName: "Fixture site", RemoteOrigin: "https://site.example.test", LocalOrigin: "http://192.168.0.30:17000",
		ControlOrigin: "https://control.example.test:30445", ControlCAPEM: control.pem, IngressCAPEM: ingress.pem,
		Issuer: issuer, GatewayKey: key(1), MobileKey: key(2), NotifyKey: key(3), ExpiresAt: time.Now().Add(time.Hour),
	}}
	inst.Access.AgentCertPEM, inst.AgentKeyPEM, _ = control.leaf(t, "agent", true)
	inst.Access.IngressCertPEM, inst.IngressKeyPEM, _ = ingress.leaf(t, "site.example.test", false)
	_, _, web := ingress.leaf(t, "gateway", true)
	_, _, machine := control.leaf(t, "control.example.test", false)
	_, _, provider := auth.leaf(t, "auth.example.test", false)
	var acknowledgments atomic.Int32
	hub := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "control.example.test" || len(r.TLS.VerifiedChains) == 0 || r.TLS.PeerCertificates[0].Subject.CommonName != "agent" {
			t.Error("unauthenticated snapshot")
		}
		switch r.URL.Path {
		case "/api/site-control/agent/snapshot":
			_ = json.NewEncoder(w).Encode(snapshot)
		case "/api/site-control/agent/ack":
			acknowledgments.Add(1)
			w.WriteHeader(204)
		default:
			w.WriteHeader(404)
		}
	}))
	pool := x509.NewCertPool()
	pool.AppendCertsFromPEM([]byte(control.pem))
	hub.TLS = &tls.Config{Certificates: []tls.Certificate{machine}, ClientCAs: pool, ClientAuth: tls.RequireAndVerifyClientCert}
	hub.StartTLS()
	defer hub.Close()
	signing, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var discoveries atomic.Int32
	var transaction atomic.Value
	idp := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != "auth.example.test" {
			t.Error("untrusted IdP target")
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/realms/gva-local/.well-known/openid-configuration":
			discoveries.Add(1)
			_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token", "userinfo_endpoint": issuer + "/info", "jwks_uri": issuer + "/keys"})
		case "/realms/gva-local/keys":
			n := base64.RawURLEncoding.EncodeToString(signing.PublicKey.N.Bytes())
			e := base64.RawURLEncoding.EncodeToString(big.NewInt(int64(signing.PublicKey.E)).Bytes())
			_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "alg": "RS256", "use": "sig", "n": n, "e": e}}})
		case "/realms/gva-local/token":
			expected := transaction.Load().(url.Values)
			id, secret, ok := r.BasicAuth()
			verifier := sha256.Sum256([]byte(r.FormValue("code_verifier")))
			wantID, wantSecret := "lan", "s2"
			if expected.Get("client_id") == "remote" {
				wantID, wantSecret = "remote", "s3"
			}
			if !ok || id != wantID || secret != wantSecret || r.FormValue("code") != "test-code" || r.FormValue("redirect_uri") != expected.Get("redirect_uri") || base64.RawURLEncoding.EncodeToString(verifier[:]) != expected.Get("code_challenge") {
				t.Error("unexpected OIDC client or missing PKCE verifier")
				w.WriteHeader(403)
				return
			}
			token, err := jwt.NewWithClaims(jwt.SigningMethodRS256, jwt.MapClaims{"iss": issuer, "aud": id, "sub": "approved", "nonce": expected.Get("nonce"), "exp": time.Now().Add(time.Minute).Unix()}).SignedString(signing)
			if err != nil {
				t.Error(err)
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]string{"id_token": token, "access_token": "fixture", "token_type": "Bearer"})
		case "/realms/gva-local/info":
			_ = json.NewEncoder(w).Encode(map[string]string{"sub": "approved", "email": "site@example.test"})
		default:
			t.Errorf("unexpected issuer path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	}))
	idp.TLS = &tls.Config{Certificates: []tls.Certificate{provider}}
	idp.StartTLS()
	defer idp.Close()

	dir := t.TempDir()
	trustFile := filepath.Join(dir, "trusted.pem")
	if err := os.WriteFile(trustFile, []byte(auth.pem), 0600); err != nil {
		t.Fatal(err)
	}
	var installed atomic.Pointer[sitevpn.Installation]
	listener, err := net.Listen("unix", filepath.Join(dir, "control.sock"))
	if err != nil {
		t.Fatal(err)
	}
	agent := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		active := installed.Load()
		if active == nil {
			w.WriteHeader(204)
			return
		}
		if r.URL.Path == "/site-access" {
			_ = json.NewEncoder(w).Encode(active)
			return
		}
		if r.Header.Get("If-Match") != active.Revision {
			w.WriteHeader(403)
			return
		}
		addr := map[string]string{"/site-access/control": hub.Listener.Addr().String(), "/site-access/issuer": idp.Listener.Addr().String()}[r.URL.Path]
		target, err := net.DialTimeout("tcp", addr, time.Second)
		if err != nil {
			t.Error(err)
			return
		}
		defer target.Close()
		user, _, _ := http.NewResponseController(w).Hijack()
		defer user.Close()
		_, _ = io.WriteString(user, "HTTP/1.1 101 Switching Protocols\r\nUpgrade: site-tls\r\nConnection: Upgrade\r\n\r\n")
		go func() { _, _ = io.Copy(target, user); _ = target.Close() }()
		_, _ = io.Copy(user, target)
	})}
	go func() { _ = agent.Serve(listener) }()
	defer agent.Close()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	runtime := NewRuntime(listener.Addr().String(), Config{LANEmergencyUsers: []string{"local-rescue"}, CustomerMobileRole: "role-from-admin", CustomerMobileTeam: "team-from-admin"}, s.db, s.cache)
	runtime.bind = "127.0.0.1:0"
	runtime.lanBind = "127.0.0.1:0"
	var manual *oidcx.SsoClient
	runtime.NativeOIDC = func() *oidcx.SsoClient { return manual }
	runtime.native = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(201) })
	runtime.useFiles = true
	defer runtime.stop()
	runtime.reconcile(ctx)
	if runtime.Current() != nil {
		t.Fatal("site activated before pairing")
	}
	if !UnmanagedLocal(ctx, s.db, rescueID, runtime.defaults.LANEmergencyUsers) {
		t.Fatal("native recovery blocked before pairing")
	}
	installed.Store(&inst)
	runtime.reconcile(ctx)
	managed := runtime.Current()
	if managed == nil || runtime.State(snapshot.SiteID) != "ready" || acknowledgments.Load() != 1 {
		t.Fatalf("site not synchronized: %s", runtime.State(snapshot.SiteID))
	}
	if managed.Service.webClient() != nil || discoveries.Load() != 0 || managed.Service.cfg.GVALocalMobileIssuer != "https://gva.example.test/api/site-wechat/local" {
		t.Fatal("pairing enabled SSO or lost mobile identity")
	}
	manual = fixtureOIDC(t, runtime.socket, &inst, oidcx.Config{Enable: true, SsoAddr: issuer, ClientId: "lan", ClientSecret: "s2", RemoteClientId: "remote", RemoteClientSecret: "s3", RedirectURL: "https://lan.example.test/callback", Scopes: []string{"openid"}}, trustFile)
	remote := managed.Service.webClient()
	if remote == nil || remote == manual || remote.Config.ClientID != "remote" || remote.Config.ClientSecret != "s3" || remote.Config.RedirectURL != "https://site.example.test/site/v17/callback" || manual.Config.RedirectURL != "https://lan.example.test/callback" || discoveries.Load() != 1 {
		t.Fatal("manual and remote clients mixed")
	}
	redirect, err := remote.AuthorizeSilentBrowser(ctx, s.cache, "/", "remote-browser")
	if err != nil {
		t.Fatal(err)
	}
	authorization, err := url.Parse(redirect)
	if err != nil || authorization.Query().Get("client_id") != "remote" || authorization.Query().Get("redirect_uri") != remote.CallbackAddr {
		t.Fatal("wrong remote client or redirect")
	}
	transaction.Store(authorization.Query())
	if identity, err := remote.CallbackBrowser(ctx, s.cache, "test-code", authorization.Query().Get("state"), "remote-browser"); err != nil || identity.Subject != "approved" {
		t.Fatalf("remote exchange failed: %v", err)
	}
	saved := manual
	manual = &oidcx.SsoClient{}
	if managed.Service.webClient() != nil {
		t.Fatal("disabled OIDC still active")
	}
	manual = saved
	if manual.ForSite("https://wrong.example.test", remote.CallbackAddr) != nil {
		t.Fatal("accepted mismatched issuer")
	}
	// A valid gateway signature and grant alone never authenticate a browser.
	webService, _, actor := fixture(t)
	webService.paired = true
	webService.nativeOIDC = runtime.NativeOIDC
	engine := gin.New()
	webService.Register(engine, nil)
	login := func(want int) {
		t.Helper()
		serve(t, engine, newRequest(t, webService, actor, "GET", prefix+"/login", "", ""), want)
	}
	login(403) // mismatched issuer
	manual = nil
	login(403)
	manual = &oidcx.SsoClient{}
	login(403)
	manual = saved
	original := managed.Service.webBinding(actor, remote)
	other := &oidcx.SsoClient{Enable: true, SsoAddr: issuer, Config: remote.Config, CallbackAddr: remote.CallbackAddr}
	other.Config.ClientID = "another-client"
	if original == "" || original == actorBinding(actor) || original == managed.Service.webBinding(actor, other) {
		t.Fatal("web session not bound to manual client")
	}
	differentSite := &Service{cfg: managed.Service.cfg, paired: true}
	differentSite.cfg.SiteID = "different"
	if original == differentSite.webBinding(actor, remote) {
		t.Fatal("web session not bound to site")
	}
	if allowed, _ := managed.Service.LANAccess(ctx, rescueID, false, 0, false); !allowed {
		t.Fatal("native recovery blocked by managed pairing")
	}
	if allowed, _ := managed.Service.LANAccess(ctx, rescueID, true, 0, false); allowed {
		t.Fatal("managed session claimed the rescue account")
	}
	if _, _, err := managed.Service.LocalEmployee(ctx, issuer, "conflict"); err == nil {
		t.Fatal("OIDC overwrote the emergency account")
	}
	if _, _, err := managed.Service.LocalEmployee(ctx, issuer, "unknown"); err == nil {
		t.Fatal("unapproved identity allowed")
	}
	destination, err := manual.AuthorizeBrowser(ctx, s.cache, "/", "fixture-browser")
	if err != nil {
		t.Fatal(err)
	}
	authURL, err := url.Parse(destination)
	if err != nil || authURL.Host != "auth.example.test" || authURL.Query().Get("code_challenge_method") != "S256" || authURL.Query().Get("client_id") != "lan" {
		t.Fatal("invalid LAN authorize URL")
	}
	transaction.Store(authURL.Query())
	identity, err := manual.CallbackBrowser(ctx, s.cache, "test-code", authURL.Query().Get("state"), "fixture-browser")
	if err != nil || identity.Subject != "approved" || identity.Issuer != issuer || identity.Email != "site@example.test" {
		t.Fatalf("LAN OIDC exchange failed: %v", err)
	}
	if _, _, err := managed.Service.LocalEmployee(ctx, identity.Issuer, identity.Subject); err != nil {
		t.Fatal(err)
	}
	if UnmanagedSubject(ctx, s.db, identity.Issuer, identity.Subject) || !UnmanagedSubject(ctx, s.db, identity.Issuer, "unrelated") {
		t.Fatal("incorrect disconnected roster identity check")
	}
	if _, err := manual.CallbackBrowser(ctx, s.cache, "test-code", authURL.Query().Get("state"), "fixture-browser"); err == nil {
		t.Fatal("replayed callback accepted")
	}
	if managed.Service.cfg.CustomerMobileRole != "role-from-admin" || managed.Service.cfg.CustomerMobileTeam != "team-from-admin" {
		t.Fatal("operator configured permissions lost")
	}
	testHTTPS := func(address, host, path string, client bool, status int) {
		t.Helper()
		trust := x509.NewCertPool()
		trust.AppendCertsFromPEM([]byte(ingress.pem))
		conf := &tls.Config{ServerName: "site.example.test", RootCAs: trust}
		if client {
			conf.Certificates = []tls.Certificate{web}
		}
		transport := &http.Transport{TLSClientConfig: conf}
		defer transport.CloseIdleConnections()
		req, _ := http.NewRequest("GET", "https://"+address+path, nil)
		req.Host = host
		resp, err := (&http.Client{Transport: transport, Timeout: 2 * time.Second}).Do(req)
		if err != nil && status == 0 {
			return
		}
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		if resp.StatusCode != status {
			t.Fatalf("received %d expected %d", resp.StatusCode, status)
		}
	}
	testHTTPS(managed.ingress, "site.example.test", "/site/v17/health", false, 0)
	testHTTPS(managed.ingress, "site.example.test", "/site/v17/health", true, 204)
	testHTTPS(managed.ingress, "site.example.test", "/site/v17/api/targets", true, 403)
	testHTTPS(managed.lan, "site.example.test", "/login", false, 201)
	testHTTPS(managed.lan, "other.example.test", "/login", false, 421)
	runtime.reconcile(ctx)
	if runtime.Current() != managed {
		t.Fatal("unchanged installation restarted")
	}
	next := inst
	next.Revision = strings.Repeat("b", 64)
	next.Access.IngressCertPEM, next.IngressKeyPEM, _ = ingress.leaf(t, "site.example.test", false)
	installed.Store(&next)
	runtime.reconcile(ctx)
	if runtime.Current() == nil || runtime.Current() == managed || acknowledgments.Load() != 2 || discoveries.Load() != 1 {
		t.Fatal("renewed site did not activate")
	}
	testHTTPS(managed.ingress, "site.example.test", "/site/v17/health", true, 0)
	managed = runtime.Current()
	installed.Store(nil)
	runtime.reconcile(ctx)
	if runtime.Current() != nil {
		t.Fatal("active after removal")
	}
	testHTTPS(managed.ingress, "site.example.test", "/site/v17/health", true, 0)
	testHTTPS(managed.lan, "site.example.test", "/login", false, 0)
	if !UnmanagedLocal(ctx, s.db, rescueID, runtime.defaults.LANEmergencyUsers) {
		t.Fatal("native recovery blocked after disconnect")
	}
}

func fixtureOIDC(t *testing.T, socket string, inst *sitevpn.Installation, config oidcx.Config, caFile string) *oidcx.SsoClient {
	t.Helper()
	trust := x509.NewCertPool()
	raw, err := os.ReadFile(caFile)
	if err != nil || !trust.AppendCertsFromPEM(raw) || config.SsoAddr != inst.Access.Issuer {
		t.Fatal("invalid isolated provider trust")
	}
	client := sitevpn.SiteClient(socket, inst.Revision, sitevpn.Issuer, config.SsoAddr, &tls.Config{RootCAs: trust, MinVersion: tls.VersionTLS12})
	t.Cleanup(client.CloseIdleConnections)
	manual, err := oidcx.NewSite(config, client)
	if err != nil {
		t.Fatal("manual OIDC fixture unavailable")
	}
	return manual
}

// TestIsolatedNightingale offers a short-lived loopback-only ingress for the
// GVA integration harness. Only an isolated connector socket may be supplied.
func TestIsolatedNightingale(t *testing.T) {
	socket := os.Getenv("N9E_TEST_N9E_SOCKET")
	if socket == "" {
		t.Skip("requires isolated GVA fixture")
	}
	bind := os.Getenv("N9E_TEST_N9E_BIND")
	address, _, err := net.SplitHostPort(bind)
	if err != nil || !net.ParseIP(address).IsLoopback() {
		t.Fatal("requires loopback bind")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
	defer cancel()
	inst, err := sitevpn.ReadInstallation(ctx, socket)
	if err != nil || inst == nil {
		t.Fatal("pair the isolated connector first")
	}
	u, err := url.Parse(inst.GVAOrigin)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("requires loopback GVA")
	}
	test, _, _ := fixture(t)
	// A fresh installation seeds the maintainer role required for site-local Web grants.
	if err := test.db.Create(&models.Role{Name: cconf.MaintainerRole}).Error; err != nil {
		t.Fatal(err)
	}
	runtime := NewRuntime(socket, Config{}, test.db, test.cache)
	runtime.bind = bind
	runtime.lanBind = ""
	if path := os.Getenv("N9E_TEST_N9E_OIDC_FILE"); path != "" {
		var config oidcx.Config
		if _, err := toml.DecodeFile(path, &config); err != nil {
			t.Fatal("invalid manual OIDC fixture")
		}
		if config.Enable {
			manual := fixtureOIDC(t, socket, inst, config, os.Getenv("N9E_TEST_N9E_ISSUER_CA_FILE"))
			runtime.NativeOIDC = func() *oidcx.SsoClient { return manual }
		}
	}
	runtime.native = http.NotFoundHandler()
	runtime.useFiles = true
	defer runtime.stop()
	runtime.reconcile(ctx)
	managed := runtime.Current()
	if managed == nil {
		t.Fatalf("activation failed: %s", runtime.State(inst.Access.SiteID))
	}
	ready := os.Getenv("N9E_TEST_N9E_READY_FILE")
	file, err := os.OpenFile(ready, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer os.Remove(ready)
	_, err = file.WriteString(managed.ingress)
	_ = file.Close()
	if err != nil {
		t.Fatal(err)
	}
	ticker := time.NewTicker(200 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			t.Fatal("ingress driver timeout")
		case <-ticker.C:
			if _, err := os.Stat(ready); os.IsNotExist(err) {
				return
			}
		}
	}
}

func TestConnectorDoesNotAcknowledgeMissingMachineKeys(t *testing.T) {
	s, snapshot, _ := fixture(t)
	delete(s.keys, "mobile")
	delete(s.keys, "notify")
	snapshot.Version++
	ack, err := s.apply(context.Background(), snapshot, time.Now())
	if err != nil || strings.Join(ack.ReadyGrantIDs, ",") != "grant-1" {
		t.Fatalf("acknowledged disabled channels %v %v", ack.ReadyGrantIDs, err)
	}
}
