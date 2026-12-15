package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/center/sso"
	"github.com/ccfos/nightingale/v6/pkg/oidcx"
	"github.com/coreos/go-oidc"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"golang.org/x/oauth2"
)

func TestBrandedLANLoginHandoff(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: store.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	const lan = "http://192.168.1.20:30301"
	const public = "https://site.example.test"
	const deepLink = "/targets?group=2"
	const loginURL = "/login?redirect=%2Ftargets%3Fgroup%3D2"
	const issuer = "https://auth.example.test/realms/site"
	idp := &oidcx.SsoClient{
		Enable: true, CallbackAddr: public + "/callback", Provider: &oidc.Provider{},
		Config: oauth2.Config{ClientID: "site", RedirectURL: public + "/callback", Endpoint: oauth2.Endpoint{AuthURL: issuer + "/authorize"}},
	}
	routes := gin.New()
	rt := &Router{
		Center:     cconf.Center{SiteAccess: cconf.SiteAccessConfig{Enable: true, LANBrandedLogin: true, LANAdminOrigin: lan}},
		SiteAccess: &siteaccess.Service{}, Sso: &sso.SsoClient{OIDC: idp}, Redis: cache,
	}
	routes.GET("/api/n9e/auth/redirect", rt.loginRedirect)
	routes.NoRoute(func(c *gin.Context) {
		if !rt.serveBrandedLANLogin(c) {
			c.String(http.StatusOK, "native page")
		}
	})

	visit := func(addr string, fetchSite string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
		t.Helper()
		rec := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, addr, nil)
		if fetchSite != "" {
			req.Header.Set("Sec-Fetch-Site", fetchSite)
		}
		for _, cookie := range cookies {
			req.AddCookie(cookie)
		}
		routes.ServeHTTP(rec, req)
		return rec
	}
	for _, path := range []string{"/login?admin", "/login?sso=cas", "/dashboard"} {
		res := visit(lan+path, "")
		if res.Body.String() != "native page" || len(res.Result().Cookies()) != 0 {
			t.Fatalf("native entry changed for %s", path)
		}
	}

	t.Run("recover only when authorization cannot start", func(t *testing.T) {
		rt.Redis = nil
		defer func() { rt.Redis = cache }()
		rec := visit(lan+loginURL, "")
		if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" ||
			!strings.Contains(rec.Body.String(), "/login?admin=&amp;redirect=%2Ftargets%3Fgroup%3D2") ||
			!strings.Contains(rec.Body.String(), "/login?redirect=%2Ftargets%3Fgroup%3D2&amp;sso=oidc") ||
			strings.Contains(rec.Body.String(), "<script>") || len(store.Keys()) != 0 || len(rec.Result().Cookies()) != 0 {
			t.Fatal("recovery started an OIDC flow or lost the original path")
		}
		html := rec.Body.String()
		for _, fragment := range []string{`href="/login-choice.css"`, `id="login-destination"`, "致慧平台", "基础架构运维", "算力运维", "数据库运维"} {
			if !strings.Contains(html, fragment) {
				t.Errorf("missing login page content %q", fragment)
			}
		}
		for _, origin := range []string{public, "https://auth.example.test"} {
			if !strings.Contains(html, `rel="preconnect" href="`+origin+`"`) {
				t.Errorf("missing preconnect to %s", origin)
			}
		}
		policy := rec.Header().Get("Content-Security-Policy")
		_, tail, ok := strings.Cut(policy, "script-src 'nonce-")
		nonce, _, end := strings.Cut(tail, "'")
		if !ok || !end || len(nonce) < 22 || strings.Contains(policy, "unsafe-inline") ||
			!strings.Contains(policy, "frame-ancestors 'none'") || !strings.Contains(html, `<script nonce="`+nonce+`">`) ||
			strings.Contains(html, issuer) || strings.Contains(html, "/assets/") {
			t.Fatal("the recovery page must only use nonce-bound scripts and must not load the application or start authentication")
		}
		unavailable := visit(public+"/login?launch="+strings.Repeat("a", 43), "")
		if !strings.Contains(unavailable.Body.String(), "统一登录暂不可用") || unavailable.Header().Get("Location") != "" {
			t.Fatal("a launch store failure should offer a manual retry without reporting a stale link")
		}
		again := visit(public+"/login?launch=expired", "")
		if !strings.Contains(again.Body.String(), "登录链接已失效") || strings.Contains(again.Body.String(), `rel="preconnect" href="`+public+`"`) ||
			strings.Contains(again.Body.String(), nonce) || len(store.Keys()) != 0 {
			t.Fatal("the canonical entry warmed its own origin, reused a nonce or created login state")
		}
	})

	start := func(entry string) (string, []*http.Cookie) {
		t.Helper()
		launch := visit(entry, "same-origin")
		launchURL := launch.Header().Get("Location")
		if launch.Code != http.StatusFound || launch.Header().Get("Cache-Control") != "no-store" ||
			launch.Header().Get("Referrer-Policy") != "no-referrer" || !strings.HasPrefix(launchURL, public+"/login?launch=") || len(launch.Result().Cookies()) != 0 {
			t.Fatal("LAN login must start the browser flow at the HTTPS origin")
		}
		auth := visit(launchURL, "cross-site")
		if auth.Code != http.StatusFound {
			t.Fatalf("authorization did not start: HTTP %d", auth.Code)
		}
		if repeated := visit(launchURL, "cross-site"); repeated.Header().Get("Location") != "" ||
			len(repeated.Result().Cookies()) != 0 || !strings.Contains(repeated.Body.String(), "登录链接已失效") {
			t.Fatal("a repeated launch must stop with a manual retry, without starting another flow")
		}
		return auth.Header().Get("Location"), auth.Result().Cookies()
	}

	address, cookies := start(lan + loginURL)
	idpURL, err := url.Parse(address)
	if err != nil {
		t.Fatal(err)
	}
	query := idpURL.Query()
	if idpURL.Host != "auth.example.test" || query.Get("prompt") != "login" || query.Get("code_challenge_method") != "S256" ||
		query.Get("nonce") == "" || query.Get("redirect_uri") != idp.CallbackAddr {
		t.Fatal("handoff did not use interactive browser authorization")
	}
	gotCookies := make(map[string]*http.Cookie)
	for _, cookie := range cookies {
		if !cookie.Secure || !cookie.HttpOnly || cookie.Domain != "" || cookie.SameSite != http.SameSiteLaxMode {
			t.Fatal("unexpected OIDC or administrator return cookie")
		}
		gotCookies[cookie.Name] = cookie
	}
	if gotCookies["n9e_oidc_browser"] == nil || gotCookies[lanAdminCookie] == nil {
		t.Fatal("browser cookies must be issued on HTTPS")
	}
	record, err := store.Get("n9e_oidc_" + query.Get("state"))
	if err != nil {
		t.Fatal(err)
	}
	var flow struct{ Redirect, Browser string }
	if err := json.Unmarshal([]byte(record), &flow); err != nil || flow.Redirect != deepLink ||
		flow.Browser != gotCookies["n9e_oidc_browser"].Value {
		t.Fatal("OIDC flow lost the original in-site path or browser binding")
	}

	admin := gotCookies[lanAdminCookie]
	for _, direct := range []struct{ path, fetchSite string }{{"/login?admin", "none"}, {"/login?admin=", "same-site"}} {
		if rec := visit(public+direct.path, direct.fetchSite, admin); rec.Body.String() != "native page" {
			t.Fatal("a normal public administrator visit switched to LAN")
		}
	}
	fallback := visit(public+"/login?admin", "same-site", admin)
	if fallback.Header().Get("Location") != lan+"/login?admin=&redirect=%2Ftargets%3Fgroup%3D2" || fallback.Code != http.StatusFound {
		t.Fatal("Keycloak administrator shortcut did not return to its original LAN site and page")
	}
	if rec := visit(public+"/login?admin", "same-site", admin); rec.Body.String() != "native page" {
		t.Fatal("LAN administrator shortcut was reusable")
	}

	boundLaunch := visit(lan+loginURL, "none").Header().Get("Location")
	// A launch on a different origin must not consume the HTTPS handoff.
	wrongOrigin := visit(strings.Replace(boundLaunch, public, lan, 1), "none")
	if wrongOrigin.Header().Get("Location") != "" || !strings.Contains(wrongOrigin.Body.String(), "登录链接已失效") {
		t.Fatal("a launch was accepted on a different origin")
	}
	if res := visit(boundLaunch, "cross-site"); res.Code != http.StatusFound || !strings.HasPrefix(res.Header().Get("Location"), issuer+"/authorize?") {
		t.Fatal("the wrong-origin request consumed the handoff")
	}

	_, pending := start(lan + loginURL + "&sso=oidc")
	store.FastForward(6 * time.Minute)
	if rec := visit(public+"/login?admin", "same-site", pending...); rec.Body.String() != "native page" {
		t.Fatal("expired LAN administrator shortcut was reused")
	}

	api := visit(lan+"/api/n9e/auth/redirect?redirect=%2Ftargets", "same-origin")
	var response struct{ Dat string }
	if err := json.Unmarshal(api.Body.Bytes(), &response); err != nil ||
		!strings.HasPrefix(response.Dat, public+"/login?launch=") || len(api.Result().Cookies()) != 0 {
		t.Fatal("direct OIDC API started a flow on an origin that cannot return its cookie")
	}

	canonical := visit(public+loginURL, "")
	if canonical.Code != http.StatusFound || !strings.HasPrefix(canonical.Header().Get("Location"), issuer+"/authorize?") ||
		!strings.Contains(canonical.Header().Get("Location"), "prompt=login") ||
		len(canonical.Result().Cookies()) != 1 || canonical.Result().Cookies()[0].Name != "n9e_oidc_browser" {
		t.Fatal("direct public login should start OIDC without a LAN recovery marker")
	}
	for _, path := range []string{"/login", "/login/", "/login?sso=oidc"} {
		if res := visit(lan+path, "none"); res.Code != http.StatusFound || !strings.HasPrefix(res.Header().Get("Location"), public+"/login?launch=") {
			t.Fatalf("expected automatic managed sign-in for %s", path)
		}
	}
	if res := visit(lan+"/login?launch=invalid", "none"); res.Header().Get("Location") != "" || !strings.Contains(res.Body.String(), "登录链接已失效") {
		t.Fatal("invalid launches must not trigger a new flow or fall through to the native page")
	}
	t.Run("dedicated TLS reverse proxy preserves the callback host", func(t *testing.T) {
		proxied := func(host, peer, proto string) *httptest.ResponseRecorder {
			rec := httptest.NewRecorder()
			req := httptest.NewRequest(http.MethodGet, "http://"+host+"/login?sso=oidc", nil)
			req.RemoteAddr = peer
			req.Header.Set("X-Forwarded-Proto", proto)
			req.Header.Set("X-Forwarded-Host", "site.example.test")
			routes.ServeHTTP(rec, req)
			return rec
		}
		ok := proxied("site.example.test", "172.22.0.5:4000", "https")
		if ok.Code != http.StatusFound || !strings.HasPrefix(ok.Header().Get("Location"), issuer+"/authorize?") {
			t.Fatal("proxy redirected the login page back to itself instead of starting OIDC")
		}
		for _, tc := range []struct{ host, peer, proto string }{
			{"wrong.example.test", "172.22.0.5:4000", "https"},
			{"site.example.test", "203.0.113.7:4000", "https"},
			{"site.example.test", "172.22.0.5:4000", "https,http"},
			{"site.example.test", "172.22.0.5:4000", ""},
		} {
			res := proxied(tc.host, tc.peer, tc.proto)
			if strings.HasPrefix(res.Header().Get("Location"), issuer) || len(res.Result().Cookies()) > 0 {
				t.Fatal("unverified callback host or proxy started an OIDC session")
			}
			if tc.host == "site.example.test" && (res.Code != http.StatusOK || !strings.Contains(res.Body.String(), "暂时无法启动统一登录")) {
				t.Fatal("invalid scheme at the configured host must stop instead of looping back to /login?sso=oidc")
			}
		}
	})

	rt.Redis = nil
	failed := visit(lan+loginURL+"&sso=oidc", "")
	if failed.Code != http.StatusOK || !strings.Contains(failed.Body.String(), "暂时无法启动统一登录") ||
		!strings.Contains(failed.Body.String(), "/login?admin=&amp;redirect=%2Ftargets%3Fgroup%3D2") || len(failed.Result().Cookies()) != 0 {
		t.Fatal("an unavailable launch store must keep the local recovery link and explain the failed attempt")
	}
	rt.Center.SiteAccess.LANBrandedLogin = false
	if visit(lan+"/login", "").Body.String() != "native page" {
		t.Fatal("branded login was enabled without opt-in")
	}
}

func TestLoginConnectionHintsOnlyWarmConfiguredHTTPSOrigins(t *testing.T) {
	const site = "https://site.example.test"
	for _, tc := range []struct {
		callback, authorization string
		want                    []string
	}{
		{site, site, nil},
		{"https://id.example.test", "https://id.example.test", []string{"https://id.example.test"}},
		{"http://192.168.1.20", "https://id.example.test:8443", []string{"https://id.example.test:8443"}},
		{"https://site.example.test;script-src", "https://*.example.test", nil},
		{"https://site.example.test/path", "https://user@id.example.test", nil},
	} {
		login := managedOIDCLogin{callbackOrigin: tc.callback, authorizationOrigin: tc.authorization}
		if got := login.connectionHints(site); !slices.Equal(got, tc.want) {
			t.Errorf("unexpected hints %v, want %v", got, tc.want)
		}
	}
}

func TestOIDCEntryRequiresAnExplicitLoginPath(t *testing.T) {
	gin.SetMode(gin.TestMode)
	store := miniredis.RunT(t)
	cache := redis.NewClient(&redis.Options{Addr: store.Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	for _, tc := range []struct {
		name                                        string
		managed, enrolled, allow, wantLogin, wantRS bool
	}{
		{"no enrollment", true, false, false, false, false},
		{"no fallback on managed failure", true, false, true, false, false},
		{"enrolled", true, true, false, true, false},
		{"managed takes precedence", true, true, true, true, false},
		{"all off", false, false, false, false, false},
		{"standalone opt in", false, false, true, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rt := newRSRouter(true)
			rt.Center.SiteAccess = cconf.SiteAccessConfig{Enable: tc.managed, AllowStandaloneOIDC: tc.allow}
			if tc.enrolled {
				rt.SiteAccess = &siteaccess.Service{}
			}
			rt.Redis = cache
			client := rt.Sso.OIDC
			client.Provider = &oidc.Provider{}
			client.DisplayName = "Company login"
			client.CallbackAddr = "https://site.example.test/callback"
			client.Config = oauth2.Config{ClientID: "lan", RedirectURL: client.CallbackAddr, Endpoint: oauth2.Endpoint{AuthURL: "https://id.example.test/authorize"}}
			routes := gin.New()
			routes.GET("/config", rt.ssoConfigNameGet)
			routes.GET("/redirect", rt.loginRedirect)
			routes.GET("/callback", rt.loginCallback)
			visit := func(path string) *httptest.ResponseRecorder {
				rec := httptest.NewRecorder()
				routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
				return rec
			}
			if rt.rsAuthEnabled() != tc.wantRS || (rt.oidcDiscoveryURL() != "") != tc.wantRS {
				t.Fatal("unexpected standalone OIDC resource server availability")
			}
			if got := visit("/config"); got.Code != http.StatusOK || strings.Contains(got.Body.String(), client.DisplayName) != tc.wantLogin {
				t.Fatalf("unexpected login methods: %s", got.Body.String())
			}
			launch := visit("/redirect")
			if launch.Code != http.StatusOK || strings.Contains(launch.Body.String(), "id.example.test/authorize") != tc.wantLogin ||
				(len(launch.Result().Cookies()) > 0) != tc.wantLogin {
				t.Fatalf("unexpected redirect or browser cookie (HTTP %d)", launch.Code)
			}
			if !tc.wantLogin {
				if resp := visit("/callback?code=test&state=test"); !strings.Contains(resp.Body.String(), "OIDC login unavailable") {
					t.Fatalf("disabled callback was not rejected: %s", resp.Body.String())
				}
			}
		})
	}
}

type linkedSite struct{ current *siteaccess.Managed }

func (s *linkedSite) Current() *siteaccess.Managed { return s.current }
func (s *linkedSite) State(string) string          { return "ready" }

func TestPairedLANLoginKeepsNativeEntry(t *testing.T) {
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	defer cache.Close()
	idp := &oidcx.SsoClient{Enable: true, SsoAddr: "https://auth.example.test/realms/gva-local", CallbackAddr: "https://site.example.test/callback", Provider: &oidc.Provider{}, Config: oauth2.Config{ClientID: "lan", RedirectURL: "https://site.example.test/callback", Endpoint: oauth2.Endpoint{AuthURL: "https://auth.example.test/realms/gva-local/auth"}}}
	link := &linkedSite{}
	rt := &Router{Center: cconf.Center{SiteAccess: cconf.SiteAccessConfig{Enable: true, LANBrandedLogin: true}}, PairedSite: link, Sso: &sso.SsoClient{OIDC: &oidcx.SsoClient{}}, Redis: cache}
	engine := gin.New()
	engine.NoRoute(func(c *gin.Context) {
		if !rt.serveBrandedLANLogin(c) {
			c.String(200, "native")
		}
	})
	visit := func(target string) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
		return rec
	}
	const lan = "http://192.168.0.30:17000"
	if visit(lan+"/login").Body.String() != "native" {
		t.Fatal("unpaired server changed login")
	}
	link.current = &siteaccess.Managed{Service: &siteaccess.Service{}}
	for _, client := range []*oidcx.SsoClient{nil, {}, idp} {
		rt.Sso.OIDC = client
		for _, path := range []string{"/login", "/login?admin", "/login?sso=oidc"} {
			if rec := visit(lan + path); rec.Body.String() != "native" || rec.Header().Get("Location") != "" {
				t.Fatal("pairing changed native login")
			}
		}
	}
	if rt.validLANClient(map[string]any{}) {
		t.Fatal("unbound legacy managed session accepted")
	}
}
