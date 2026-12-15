package router

import (
	"crypto/rand"
	_ "embed"
	"encoding/base64"
	"errors"
	"html/template"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/logx"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
)

const (
	lanAdminCookie    = "__Host-n9e_lan_admin"
	lanOIDCLaunchKey  = "n9e_lan_oidc_launch:"
	lanAdminReturnKey = "n9e_lan_admin_return:"
	lanAdminReturnTTL = 5 * time.Minute
)

//go:embed login_choice.html
var loginChoiceHTML string

var brandedLANLoginPage = template.Must(template.New("branded-lan-login").Parse(loginChoiceHTML))

type brandedLANLoginCopy struct {
	Language    string
	Destination string
	LocalLogin  string
	Nonce       string
	Preconnect  []string
	Expired     bool
}

func (page brandedLANLoginCopy) Text(zh, en string) string {
	if page.Language == "zh-CN" {
		return zh
	}
	return en
}

type managedOIDCLogin struct {
	callbackOrigin      string
	lanAdminOrigin      string
	authorizationOrigin string
}

// Only bare, configured HTTPS origins may enter a connection hint or a CSP
// directive. Never prefetch a launch URL or initiate a browser flow here.
var loginHintOrigin = regexp.MustCompile(`^https://([a-z0-9.-]+|\[[a-f0-9:]+\])(:[0-9]+)?$`)

func (login managedOIDCLogin) connectionHints(current string) []string {
	var hints []string
	for _, origin := range []string{login.callbackOrigin, login.authorizationOrigin} {
		if origin != current && loginHintOrigin.MatchString(origin) && !slices.Contains(hints, origin) {
			hints = append(hints, origin)
		}
	}
	return hints
}

func httpLoginOrigin(u *url.URL) string {
	if u == nil || u.Hostname() == "" || u.User != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return ""
	}
	host := strings.ToLower(u.Host)
	if u.Scheme == "https" && u.Port() == "443" || u.Scheme == "http" && u.Port() == "80" {
		host = strings.TrimSuffix(host, ":"+u.Port())
	}
	return u.Scheme + "://" + host
}

// Keep the discovery response, direct redirect and callback under the same
// policy. An unavailable managed site must never fall back to username login.
func (rt *Router) browserOIDCEnabled() bool {
	site := rt.Center.SiteAccess
	client := rt.Sso.CurrentOIDC()
	if client == nil {
		return false
	}
	if pair := rt.currentPair(); pair != nil {
		return site.Enable && pair.Service.ClientBinding(client) != ""
	}
	if !site.StandaloneOIDCEnabled() && !(site.Enable && rt.SiteAccess != nil) {
		return false
	}
	client.RLock()
	defer client.RUnlock()
	return client.Enable && client.Provider != nil
}

func (rt *Router) managedOIDCLogin() (managedOIDCLogin, bool) {
	if rt.SiteAccess == nil || !rt.Center.SiteAccess.Enable || !rt.Center.SiteAccess.LANBrandedLogin || !rt.browserOIDCEnabled() {
		return managedOIDCLogin{}, false
	}
	oidc := rt.Sso.CurrentOIDC()
	oidc.RLock()
	enabled, callbackAddr, authURL := oidc.Enable, oidc.CallbackAddr, oidc.Config.Endpoint.AuthURL
	oidc.RUnlock()
	callback, err := url.Parse(callbackAddr)
	if err != nil || !enabled {
		return managedOIDCLogin{}, false
	}
	login := managedOIDCLogin{callbackOrigin: httpLoginOrigin(callback)}
	if login.callbackOrigin == "" {
		return login, false
	}
	if auth, err := url.Parse(authURL); err == nil {
		login.authorizationOrigin = httpLoginOrigin(auth)
	}
	lan, err := url.Parse(rt.Center.SiteAccess.LANAdminOrigin)
	if err == nil && lan.Path == "" && lan.RawQuery == "" && !lan.ForceQuery && lan.Fragment == "" {
		if lan.Scheme == "https" || (lan.Scheme == "http" && net.ParseIP(lan.Hostname()).IsPrivate()) {
			login.lanAdminOrigin = httpLoginOrigin(lan)
		}
	}
	return login, true
}

func (login managedOIDCLogin) isCallbackHost(r *http.Request) bool {
	return httpLoginOrigin(&url.URL{Scheme: "https", Host: r.Host}) == login.callbackOrigin
}

func (login managedOIDCLogin) requestOrigin(r *http.Request) string {
	// A dedicated TLS proxy can run in another container. Only recognize
	// HTTPS for the exact configured callback Host. Never take a destination
	// from forwarded headers or change the origin checks for other routes.
	if r.TLS == nil && len(r.Header.Values("X-Forwarded-Proto")) == 1 && r.Header.Get("X-Forwarded-Proto") == "https" {
		peer, _, _ := net.SplitHostPort(r.RemoteAddr)
		if net.ParseIP(peer).IsPrivate() && login.isCallbackHost(r) {
			return login.callbackOrigin
		}
	}
	origin, _ := url.Parse(sshTerminalRequestOrigin(r))
	return httpLoginOrigin(origin)
}

func loginEntryPath(key, value, redirect string) string {
	params := url.Values{key: {value}}
	if redirect != "/" {
		params.Set("redirect", redirect)
	}
	return "/login?" + params.Encode()
}

func recoveryToken() string {
	var raw [32]byte
	_, _ = rand.Read(raw[:])
	return base64.RawURLEncoding.EncodeToString(raw[:])
}

func loginEntryHeaders(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
}

func (rt *Router) serveBrandedLANLogin(c *gin.Context) bool {
	if c.Request.Method != http.MethodGet || strings.TrimSuffix(c.Request.URL.Path, "/") != "/login" {
		return false
	}
	login, enabled := rt.managedOIDCLogin()
	if !enabled {
		return false
	}
	query := c.Request.URL.Query()
	if query.Has("admin") {
		return rt.returnToLANAdmin(c, login)
	}
	if provider := query.Get("sso"); !query.Has("launch") && provider != "" && !strings.EqualFold(provider, "oidc") {
		return false
	}

	// The normal entry is the provider's credential form. Only explicit
	// administrator links may switch to local password authentication.
	loginEntryHeaders(c)
	redirect := localLoginRedirect(query.Get("redirect"))
	var err error
	if query.Has("launch") {
		ticket := query.Get("launch")
		validOrigin := login.lanAdminOrigin != "" && strings.HasPrefix(login.callbackOrigin, "https://") &&
			login.requestOrigin(c.Request) == login.callbackOrigin
		if !validOrigin || len(ticket) != 43 {
			rt.renderLoginRecovery(c, login, redirect, true)
			return true
		}
		if rt.Redis == nil {
			rt.renderLoginRecovery(c, login, redirect, false)
			return true
		}
		// Never replay a ticket or start a second flow on reload/back.
		var saved string
		saved, err = rt.Redis.GetDel(c.Request.Context(), lanOIDCLaunchKey+ticket).Result()
		if errors.Is(err, redis.Nil) {
			rt.renderLoginRecovery(c, login, redirect, true)
			return true
		}
		if err == nil {
			redirect = localLoginRedirect(saved)
			err = rt.startLANOIDC(c, redirect)
		}
	} else {
		var destination string
		destination, err = rt.managedAuthorizationURL(c, login, redirect, true)
		if err == nil {
			c.Redirect(http.StatusFound, destination)
		}
	}
	if err != nil {
		logx.Warningf(c.Request.Context(), "managed site login unavailable: %v", err)
		rt.renderLoginRecovery(c, login, redirect, false)
	}
	return true
}

func (rt *Router) renderLoginRecovery(c *gin.Context, login managedOIDCLogin, redirect string, expired bool) {
	origin := login.requestOrigin(c.Request)
	language := strings.ToLower(strings.TrimSpace(c.GetHeader("Accept-Language")))
	page := brandedLANLoginCopy{
		Language:    "en",
		Destination: loginEntryPath("sso", "oidc", redirect),
		LocalLogin:  loginEntryPath("admin", "", redirect),
		Nonce:       rand.Text(),
		Preconnect:  login.connectionHints(origin),
		Expired:     expired,
	}
	if strings.HasPrefix(language, "zh") || language == "" {
		page.Language = "zh-CN"
	}
	c.Header("Content-Type", "text/html; charset=utf-8")
	policy := "default-src 'none'; base-uri 'none'; frame-ancestors 'none'; form-action 'none'; img-src 'self'; style-src 'self'; script-src 'nonce-" + page.Nonce + "'"
	if len(page.Preconnect) != 0 {
		policy += "; connect-src " + strings.Join(page.Preconnect, " ")
	}
	c.Header("Content-Security-Policy", policy)
	c.Status(http.StatusOK)
	if err := brandedLANLoginPage.Execute(c.Writer, page); err != nil {
		logx.Warningf(c.Request.Context(), "failed to render login recovery: %v", err)
	}
}

func (rt *Router) managedAuthorizationURL(c *gin.Context, login managedOIDCLogin, redirect string, interactive bool) (string, error) {
	origin := login.requestOrigin(c.Request)
	if origin == login.callbackOrigin {
		rt.clearLANAdminReturn(c)
		return rt.browserAuthorizationURL(c, redirect, interactive)
	}
	if !strings.HasPrefix(login.callbackOrigin, "https://") {
		return "", errors.New("OIDC must start at its configured callback origin")
	}
	if origin != login.lanAdminOrigin || login.lanAdminOrigin == "" {
		// We already tried the canonical URL. Missing or ambiguous proxy
		// headers must lead to a recovery page instead of a redirect loop.
		if interactive && strings.EqualFold(c.Query("sso"), "oidc") && login.isCallbackHost(c.Request) {
			return "", errors.New("cannot confirm HTTPS on the configured OIDC callback host")
		}
		return login.callbackOrigin + loginEntryPath("sso", "oidc", redirect), nil
	}
	if rt.Redis == nil {
		return "", errors.New("OIDC launch store unavailable")
	}
	ticket := recoveryToken()
	if err := rt.Redis.Set(c.Request.Context(), lanOIDCLaunchKey+ticket, redirect, time.Minute).Err(); err != nil {
		return "", err
	}
	return login.callbackOrigin + loginEntryPath("launch", ticket, "/"), nil
}

func (rt *Router) startLANOIDC(c *gin.Context, redirect string) error {
	token := recoveryToken()
	if err := rt.Redis.Set(c.Request.Context(), lanAdminReturnKey+token, redirect, lanAdminReturnTTL).Err(); err != nil {
		return err
	}
	destination, err := rt.browserAuthorizationURL(c, redirect, true)
	if err != nil {
		_ = rt.Redis.Del(c.Request.Context(), lanAdminReturnKey+token).Err()
		return err
	}
	rt.clearLANAdminReturn(c)
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie(lanAdminCookie, token, int(lanAdminReturnTTL/time.Second), "/", "", true, true)
	c.Redirect(http.StatusFound, destination)
	return nil
}

func (rt *Router) clearLANAdminReturn(c *gin.Context) {
	if token, err := c.Cookie(lanAdminCookie); err == nil {
		if rt.Redis != nil && len(token) == 43 {
			_ = rt.Redis.Del(c.Request.Context(), lanAdminReturnKey+token).Err()
		}
		c.SetSameSite(http.SameSiteLaxMode)
		c.SetCookie(lanAdminCookie, "", -1, "/", "", true, true)
	}
}

func (rt *Router) returnToLANAdmin(c *gin.Context, login managedOIDCLogin) bool {
	// The IdP's administrator link uses the bare query and has no referrer.
	// Local links use admin=, and direct browser address entries use Fetch-Site "none".
	fetchSite := c.GetHeader("Sec-Fetch-Site")
	if login.lanAdminOrigin == "" || login.lanAdminOrigin == login.callbackOrigin ||
		login.requestOrigin(c.Request) != login.callbackOrigin || c.Request.URL.RawQuery != "admin" ||
		fetchSite == "none" || fetchSite == "same-origin" || rt.Redis == nil {
		return false
	}
	token, _ := c.Cookie(lanAdminCookie)
	if len(token) != 43 {
		return false
	}
	redirect, err := rt.Redis.GetDel(c.Request.Context(), lanAdminReturnKey+token).Result()
	rt.clearLANAdminReturn(c)
	if err != nil {
		return false
	}
	loginEntryHeaders(c)
	c.Redirect(http.StatusFound, login.lanAdminOrigin+loginEntryPath("admin", "", localLoginRedirect(redirect)))
	return true
}
