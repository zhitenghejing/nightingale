package sso

import (
	"errors"
	"net/netip"
	"net/url"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/pkg/oidcx"
)

// The LAN client has its own credentials and /callback registration. Never
// copy the remote maintenance client's secret into the employee login setup.
const managedOIDC = `
# 中控托管站点的员工登录。优先使用 HTTPS 回调，可信内网的私有 IPv4 地址也可使用 HTTP。
# 身份以中控名册为准，角色和团队由夜莺管理员分配。
Enable = true
DisplayName = '统一账号登录'
RedirectURL = '' # https://本站域名/callback
SsoAddr = '' # VPN 配对时填写本站 HTTPS 签发者，静态站点可留空继承 Center.SiteAccess.Issuer
SsoLogoutAddr = ''
ClientId = ''
ClientSecret = ''
# VPN 自动接入的远程网页登录使用独立客户端，静态站点仍使用配置文件。
RemoteClientId = ''
RemoteClientSecret = ''
ProxyURL = ''
BackchannelURL = ''
CoverAttributes = false
DefaultRoles = []
DefaultTeams = []
Scopes = ['openid', 'profile', 'email', 'phone']

[Attributes]
Username = 'preferred_username'
Nickname = 'nickname'
Phone = 'phone_number'
Email = 'email'
`

func oidcTemplate(site cconf.SiteAccessConfig) string {
	if site.Enable {
		return managedOIDC
	}
	return OIDC
}

// ReloadOIDC applies the same policy at startup, on an administrator save and
// on background reload. Blank enrollment fields must not trigger discovery.
func (s *SsoClient) ReloadOIDC(content string) error {
	return s.reloadOIDC(content, nil)
}

func (s *SsoClient) reloadOIDC(content string, expected *uint64) error {
	var cfg oidcx.Config
	err := toml.Unmarshal([]byte(content), &cfg)
	if err == nil {
		if s.automaticSite {
			cfg, err = pairedOIDCConfig(cfg)
		} else {
			cfg, err = loginOIDCConfig(s.siteAccess, cfg)
		}
	}
	if err != nil {
		_ = s.publishOIDC(oidcx.Config{}, expected)
		return err
	}
	return s.publishOIDC(cfg, expected)
}

// Pairing supplies the trusted issuer at runtime. No browser flow is
// admitted until the active site confirms the configured issuer.
func pairedOIDCConfig(cfg oidcx.Config) (oidcx.Config, error) {
	if !cfg.Enable || cfg.SsoAddr == "" || cfg.ClientId == "" || cfg.ClientSecret == "" || cfg.RedirectURL == "" {
		return oidcx.Config{}, nil
	}
	issuer, err := url.Parse(cfg.SsoAddr)
	if err != nil || issuer.Scheme != "https" || issuer.Hostname() == "" || issuer.User != nil || issuer.RawQuery != "" || issuer.Fragment != "" || cfg.SkipTlsVerify {
		return oidcx.Config{}, errors.New("paired OIDC requires a trusted HTTPS issuer")
	}
	if (cfg.RemoteClientId == "") != (cfg.RemoteClientSecret == "") || cfg.RemoteClientId == cfg.ClientId || cfg.RemoteClientSecret == cfg.ClientSecret {
		return oidcx.Config{}, errors.New("configure a separate remote OIDC client and secret")
	}
	return managedLoginConfig(cfg)
}

func loginOIDCConfig(site cconf.SiteAccessConfig, cfg oidcx.Config) (oidcx.Config, error) {
	if !cfg.Enable || site.StandaloneOIDCEnabled() {
		return cfg, nil
	}
	if !site.Enable || site.SiteID == "" || site.Issuer == "" ||
		strings.TrimSpace(cfg.ClientId) == "" || strings.TrimSpace(cfg.ClientSecret) == "" || cfg.RedirectURL == "" {
		return oidcx.Config{}, nil
	}
	if cfg.SsoAddr != "" && cfg.SsoAddr != site.Issuer {
		return oidcx.Config{}, errors.New("LAN OIDC issuer must match Center.SiteAccess.Issuer")
	}
	if cfg.ClientId == site.ClientID {
		return oidcx.Config{}, errors.New("LAN OIDC and remote site access require separate clients")
	}
	cfg.SsoAddr = site.Issuer
	return managedLoginConfig(cfg)
}

func managedLoginConfig(cfg oidcx.Config) (oidcx.Config, error) {
	callback, err := url.Parse(cfg.RedirectURL)
	if err != nil || callback.Hostname() == "" || callback.User != nil ||
		!strings.HasSuffix(callback.EscapedPath(), "/callback") || callback.RawQuery != "" ||
		callback.ForceQuery || callback.Fragment != "" {
		return oidcx.Config{}, errors.New("invalid LAN OIDC callback URL")
	}
	// Match the private IPv4 origin registered by the site controller.
	if callback.Scheme != "https" {
		ip, err := netip.ParseAddr(callback.Hostname())
		if callback.Scheme != "http" || err != nil || !ip.Is4() || !ip.IsPrivate() {
			return oidcx.Config{}, errors.New("invalid LAN OIDC callback URL")
		}
	}
	cfg.CoverAttributes = false
	cfg.DefaultRoles, cfg.DefaultTeams = nil, nil
	return cfg, nil
}
