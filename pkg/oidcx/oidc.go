package oidcx

import (
	"context"
	"crypto/tls"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ccfos/nightingale/v6/storage"

	oidc "github.com/coreos/go-oidc"
	"github.com/google/uuid"
	"github.com/toolkits/pkg/logger"
	"golang.org/x/oauth2"
)

type SsoClient struct {
	Enable          bool
	Verifier        *oidc.IDTokenVerifier
	Config          oauth2.Config
	SsoAddr         string
	SsoLogoutAddr   string
	CallbackAddr    string
	CoverAttributes bool
	DisplayName     string
	Attributes      struct {
		Username string
		Nickname string
		Phone    string
		Email    string
	}
	DefaultRoles []string
	DefaultTeams []int64

	Ctx      context.Context
	Provider *oidc.Provider
	sync.RWMutex
}

type Config struct {
	Enable          bool
	DisplayName     string
	RedirectURL     string
	SsoAddr         string
	SsoLogoutAddr   string
	ClientId        string
	ClientSecret    string
	CoverAttributes bool
	SkipTlsVerify   bool
	ProxyURL        string
	BackchannelURL  string
	Attributes      struct {
		Username string
		Nickname string
		Phone    string
		Email    string
	}
	DefaultRoles []string
	DefaultTeams []int64
	Scopes       []string
}

func New(cf Config) (*SsoClient, error) {
	var s = &SsoClient{}
	if !cf.Enable {
		return s, nil
	}
	err := s.Reload(cf)
	return s, err
}

func (s *SsoClient) Reload(cf Config) error {
	s.Lock()
	defer s.Unlock()
	if !cf.Enable {
		s.Enable = cf.Enable
		return nil
	}

	if cf.Attributes.Username == "" {
		cf.Attributes.Username = "sub"
	}

	s.Enable = cf.Enable
	s.SsoAddr = cf.SsoAddr
	s.SsoLogoutAddr = cf.SsoLogoutAddr
	s.CallbackAddr = cf.RedirectURL
	s.CoverAttributes = cf.CoverAttributes
	s.Attributes.Username = cf.Attributes.Username
	s.Attributes.Nickname = cf.Attributes.Nickname
	s.Attributes.Phone = cf.Attributes.Phone
	s.Attributes.Email = cf.Attributes.Email
	s.DisplayName = cf.DisplayName
	s.DefaultRoles = cf.DefaultRoles
	s.DefaultTeams = cf.DefaultTeams
	s.Ctx = context.Background()

	if cf.SkipTlsVerify || cf.ProxyURL != "" || cf.BackchannelURL != "" {
		client, err := oidcHTTPClient(cf)
		if err != nil {
			return err
		}
		s.Ctx = context.WithValue(s.Ctx, oauth2.HTTPClient, client)
	}

	provider, err := oidc.NewProvider(s.Ctx, cf.SsoAddr)
	if err != nil {
		return err
	}
	oidcConfig := &oidc.Config{
		ClientID: cf.ClientId,
	}

	s.Verifier = provider.Verifier(oidcConfig)
	s.Provider = provider
	s.Config = oauth2.Config{
		ClientID:     cf.ClientId,
		ClientSecret: cf.ClientSecret,
		Endpoint:     provider.Endpoint(),
		RedirectURL:  cf.RedirectURL,
		Scopes:       cf.Scopes,
	}

	if len(s.Config.Scopes) == 0 {
		s.Config.Scopes = []string{oidc.ScopeOpenID, "profile", "email", "phone"}
	}

	return nil
}

func oidcHTTPClient(cf Config) (*http.Client, error) {
	if cf.ProxyURL != "" && cf.BackchannelURL != "" {
		return nil, fmt.Errorf("OIDC ProxyURL and BackchannelURL cannot be combined")
	}
	transport := &http.Transport{}
	if cf.ProxyURL != "" || cf.BackchannelURL != "" {
		transport = http.DefaultTransport.(*http.Transport).Clone()
	}
	if cf.SkipTlsVerify {
		transport.TLSClientConfig = &tls.Config{InsecureSkipVerify: true}
	}
	client := &http.Client{Transport: transport}
	if cf.ProxyURL != "" {
		proxy, err := url.Parse(cf.ProxyURL)
		if err != nil || proxy.Hostname() == "" || (proxy.Scheme != "http" && proxy.Scheme != "https") ||
			proxy.User != nil || proxy.Path != "" || proxy.RawQuery != "" || proxy.Fragment != "" {
			return nil, fmt.Errorf("invalid OIDC proxy URL")
		}
		transport.Proxy = http.ProxyURL(proxy)
	}
	if cf.BackchannelURL != "" {
		issuer, err := url.Parse(cf.SsoAddr)
		if err != nil || issuer.Scheme != "https" || issuer.Hostname() == "" {
			return nil, fmt.Errorf("OIDC backchannel requires a public HTTPS issuer")
		}
		backend, err := url.Parse(cf.BackchannelURL)
		if err != nil || backend.Hostname() == "" ||
			(backend.Scheme != "https" && (backend.Scheme != "http" || !net.ParseIP(backend.Hostname()).IsLoopback())) ||
			backend.User != nil || (backend.Path != "" && backend.Path != "/") || backend.RawQuery != "" || backend.Fragment != "" {
			return nil, fmt.Errorf("OIDC backchannel must be an HTTPS or loopback HTTP origin")
		}
		transport.Proxy = nil
		client.Transport = backchannelTransport{transport: transport, issuer: issuer, backend: backend}
		client.Timeout = 12 * time.Second
	}
	return client, nil
}

// Keep public issuer verification and authorization URLs while routing
// requests under the issuer path to the configured server-side origin.
type backchannelTransport struct {
	transport http.RoundTripper
	issuer    *url.URL
	backend   *url.URL
}

func (t backchannelTransport) RoundTrip(req *http.Request) (*http.Response, error) {
	path := strings.TrimRight(t.issuer.Path, "/")
	if req.URL.Scheme != t.issuer.Scheme || req.URL.Host != t.issuer.Host ||
		(req.URL.Path != path && !strings.HasPrefix(req.URL.Path, path+"/")) {
		return t.transport.RoundTrip(req)
	}
	local := req.Clone(req.Context())
	local.Host = req.URL.Host
	local.URL.Scheme, local.URL.Host = t.backend.Scheme, t.backend.Host
	local.Header.Set("X-Forwarded-Host", req.URL.Host)
	local.Header.Set("X-Forwarded-Proto", req.URL.Scheme)
	return t.transport.RoundTrip(local)
}

func (s *SsoClient) GetDisplayName() string {
	s.RLock()
	defer s.RUnlock()
	if !s.Enable {
		return ""
	}

	return s.DisplayName
}

func (s *SsoClient) GetSsoLogoutAddr(idToken string) string {
	s.RLock()
	defer s.RUnlock()
	if !s.Enable {
		return ""
	}

	return s.replaceIdTokenTemplate(s.SsoLogoutAddr, idToken)
}

// replaceIdTokenTemplate 替换登出 URL 中的 {{$__id_token__}} 模板变量
func (s *SsoClient) replaceIdTokenTemplate(logoutAddr, idToken string) string {
	if idToken == "" {
		return logoutAddr
	}
	return strings.ReplaceAll(logoutAddr, "{{$__id_token__}}", idToken)
}

func wrapStateKey(key string) string {
	return "n9e_oidc_" + key
}

// Authorize return the sso authorize location with state
func (s *SsoClient) Authorize(redis storage.Redis, redirect string) (string, error) {
	s.RLock()
	defer s.RUnlock()

	state := uuid.New().String()
	ctx := context.Background()

	err := redis.Set(ctx, wrapStateKey(state), redirect, time.Duration(300*time.Second)).Err()
	if err != nil {
		return "", err
	}

	return s.Config.AuthCodeURL(state), nil
}

func fetchRedirect(redis storage.Redis, ctx context.Context, state string) (string, error) {
	return redis.Get(ctx, wrapStateKey(state)).Result()
}

func deleteRedirect(redis storage.Redis, ctx context.Context, state string) error {
	return redis.Del(ctx, wrapStateKey(state)).Err()
}

// Callback 用 code 兑换 accessToken 以及 用户信息,
func (s *SsoClient) Callback(redis storage.Redis, ctx context.Context, code, state string) (*CallbackOutput, error) {
	ret, err := s.exchangeUser(code)
	if err != nil {
		return nil, fmt.Errorf("sso_exchange_user fail. code:%s, error:%v", code, err)
	}

	ret.Redirect, err = fetchRedirect(redis, ctx, state)
	if err != nil {
		logger.Errorf("get redirect err:%v code:%s state:%s", code, state, err)
	}

	err = deleteRedirect(redis, ctx, state)
	if err != nil {
		logger.Errorf("delete redirect err:%v code:%s state:%s", code, state, err)
	}
	return ret, nil
}

type CallbackOutput struct {
	Redirect    string `json:"redirect"`
	Msg         string `json:"msg"`
	AccessToken string `json:"accessToken"`
	IdToken     string `json:"idToken"`
	Username    string `json:"username"`
	Nickname    string `json:"nickname"`
	Phone       string `yaml:"phone"`
	Email       string `yaml:"email"`
}

func (s *SsoClient) exchangeUser(code string) (*CallbackOutput, error) {
	s.RLock()
	defer s.RUnlock()

	oauth2Token, err := s.Config.Exchange(s.Ctx, code)
	if err != nil {
		return nil, fmt.Errorf("failed to exchange token: %v", err)
	}

	rawIDToken, ok := oauth2Token.Extra("id_token").(string)
	if !ok {
		rerr := fmt.Errorf("sso_exchange_user: no ID token in OAuth response")
		logger.Error(rerr)
		return nil, rerr
	}

	idToken, err := s.Verifier.Verify(s.Ctx, rawIDToken)
	if err != nil {
		rerr := fmt.Errorf("sso_exchange_user: failed to verify ID token: %w", err)
		logger.Error(rerr)
		return nil, rerr
	}

	logger.Debug("sso_exchange_user: verified ID token")

	data := map[string]interface{}{}
	if err := idToken.Claims(&data); err != nil {
		rerr := fmt.Errorf("sso_exchange_user: failed to parse ID token: %w", err)
		logger.Error(rerr)
		return nil, rerr
	}

	for k, v := range data {
		logger.Debugf("sso_exchange_user: oidc info key:%s value:%v", k, v)
	}

	output := &CallbackOutput{
		AccessToken: oauth2Token.AccessToken,
		IdToken:     rawIDToken,
		Username:    extractClaim(data, s.Attributes.Username),
		Nickname:    extractClaim(data, s.Attributes.Nickname),
		Phone:       extractClaim(data, s.Attributes.Phone),
		Email:       extractClaim(data, s.Attributes.Email),
	}

	userInfo, err := s.Provider.UserInfo(s.Ctx, oauth2.StaticTokenSource(oauth2Token))
	if err != nil {
		logger.Errorf("sso_exchange_user: failed to get userinfo: %v", err)
		return output, nil
	}

	if userInfo == nil {
		logger.Errorf("sso_exchange_user: userinfo is nil")
		return output, nil
	}

	logger.Debugf("sso_exchange_user: userinfo subject:%s email:%s profile:%s", userInfo.Subject, userInfo.Email, userInfo.Profile)
	if output.Email == "" {
		output.Email = userInfo.Email
	}

	data = map[string]interface{}{}
	userInfo.Claims(&data)
	logger.Debugf("sso_exchange_user: userinfo claims:%+v", data)

	if output.Nickname == "" {
		output.Nickname = extractClaim(data, s.Attributes.Nickname)
	}

	if output.Phone == "" {
		output.Phone = extractClaim(data, s.Attributes.Phone)
	}

	return output, nil
}

// VerifyAccessToken validates an external IdP-issued OAuth access token in
// Resource Server mode and maps it to the configured user attributes. It reuses
// the OIDC login provider's JWKS to check the token signature, the issuer and
// the expiry, and requires the token's `aud` to contain audience (this n9e
// service's resource identifier) so a token minted for another application
// cannot be replayed here. The returned CallbackOutput carries only the
// user-identity fields; the token fields are left empty.
func (s *SsoClient) VerifyAccessToken(ctx context.Context, rawToken, audience string) (*CallbackOutput, error) {
	s.RLock()
	defer s.RUnlock()

	if !s.Enable || s.Provider == nil {
		return nil, fmt.Errorf("oidc is not enabled")
	}
	if audience == "" {
		return nil, fmt.Errorf("rs audience is not configured")
	}

	// A verifier bound to the resource audience — separate from s.Verifier,
	// whose audience is the OIDC login client id. The provider's remote JWKS is
	// shared, so this allocation does no network I/O.
	verifier := s.Provider.Verifier(&oidc.Config{ClientID: audience})
	token, err := verifier.Verify(ctx, rawToken)
	if err != nil {
		return nil, err
	}

	data := map[string]interface{}{}
	if err := token.Claims(&data); err != nil {
		return nil, fmt.Errorf("failed to parse access token claims: %v", err)
	}

	username := extractClaim(data, s.Attributes.Username)
	if username == "" {
		return nil, fmt.Errorf("username claim %q is empty in access token", s.Attributes.Username)
	}

	return &CallbackOutput{
		Username: username,
		Nickname: extractClaim(data, s.Attributes.Nickname),
		Phone:    extractClaim(data, s.Attributes.Phone),
		Email:    extractClaim(data, s.Attributes.Email),
	}, nil
}

func extractClaim(data map[string]interface{}, key string) string {
	if value, ok := data[key]; ok {
		if strValue, ok := value.(string); ok {
			return strValue
		}
	}
	return ""
}
