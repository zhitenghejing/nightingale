package sso

import (
	"errors"
	"net/url"
	"strings"

	"github.com/BurntSushi/toml"
	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/pkg/oidcx"
)

// The LAN client has its own credentials and /callback registration. Never
// copy the remote maintenance client's secret into the employee login setup.
const managedOIDC = `
# 中控托管站点的员工登录。填入本站独立的 LAN 客户端和 HTTPS 回调地址。
# 身份以中控名册为准，角色和团队由夜莺管理员分配。
Enable = true
DisplayName = '统一账号登录'
RedirectURL = '' # https://本站域名/callback
SsoAddr = '' # 留空沿用 Center.SiteAccess.Issuer
SsoLogoutAddr = ''
ClientId = ''
ClientSecret = ''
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
	var cfg oidcx.Config
	err := toml.Unmarshal([]byte(content), &cfg)
	if err == nil {
		cfg, err = loginOIDCConfig(s.siteAccess, cfg)
	}
	if err != nil {
		_ = s.OIDC.Reload(oidcx.Config{})
		return err
	}
	return s.OIDC.Reload(cfg)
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
	callback, err := url.Parse(cfg.RedirectURL)
	if err != nil || callback.Scheme != "https" || callback.Hostname() == "" || callback.User != nil ||
		!strings.HasSuffix(callback.EscapedPath(), "/callback") || callback.RawQuery != "" ||
		callback.ForceQuery || callback.Fragment != "" {
		return oidcx.Config{}, errors.New("invalid LAN OIDC callback URL")
	}
	cfg.SsoAddr = site.Issuer
	cfg.CoverAttributes = false
	cfg.DefaultRoles, cfg.DefaultTeams = nil, nil
	return cfg, nil
}
