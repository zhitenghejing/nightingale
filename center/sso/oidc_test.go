package sso

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"

	"github.com/BurntSushi/toml"
	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/memsto"
	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/oidcx"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestManagedOIDCDefaults(t *testing.T) {
	site := cconf.SiteAccessConfig{Enable: true, Issuer: "https://id.example.invalid", SiteID: "dev", ClientID: "remote"}
	var seed oidcx.Config
	require.NoError(t, toml.Unmarshal([]byte(oidcTemplate(site)), &seed))
	require.True(t, seed.Enable)
	require.Empty(t, seed.DefaultRoles)
	require.Empty(t, seed.DefaultTeams)
	require.False(t, seed.CoverAttributes)
	client := &SsoClient{OIDC: &oidcx.SsoClient{}, siteAccess: site}
	require.NoError(t, client.ReloadOIDC(oidcTemplate(site)))
	require.False(t, client.OIDC.Enable, "blank LAN credentials must not initiate discovery")

	var standalone oidcx.Config
	require.NoError(t, toml.Unmarshal([]byte(oidcTemplate(cconf.SiteAccessConfig{})), &standalone))
	require.False(t, standalone.Enable)
	standalone.Enable = true
	standalone.ClientId, standalone.ClientSecret = "lan", "test-secret"
	standalone.SsoAddr = site.Issuer
	standalone.RedirectURL = "https://site.example.invalid/callback"
	standalone.DefaultTeams = []int64{1}
	config, err := loginOIDCConfig(site, standalone)
	require.NoError(t, err)
	require.True(t, config.Enable)
	require.Empty(t, config.DefaultRoles)
	require.Empty(t, config.DefaultTeams)
	require.False(t, config.CoverAttributes)
	cfg, err := loginOIDCConfig(cconf.SiteAccessConfig{}, standalone)
	require.NoError(t, err)
	require.False(t, cfg.Enable, "a saved OIDC client alone cannot activate standalone login")
	cfg, err = loginOIDCConfig(cconf.SiteAccessConfig{AllowStandaloneOIDC: true}, standalone)
	require.NoError(t, err)
	require.Equal(t, standalone, cfg)
}

func TestManagedOIDCReload(t *testing.T) {
	const issuer = "https://id.example.invalid"
	discovery := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`, issuer, issuer+"/auth", issuer+"/token", issuer+"/jwks")
	}))
	defer discovery.Close()
	site := cconf.SiteAccessConfig{Enable: true, AllowStandaloneOIDC: true, SiteID: "dev", Issuer: issuer, ClientID: "remote"}
	client := &SsoClient{OIDC: &oidcx.SsoClient{}, siteAccess: site}
	content := fmt.Sprintf(`Enable = true
DisplayName = "SSO"
ClientId = "lan"
ClientSecret = "test-secret"
RedirectURL = "https://site.example.invalid/callback"
BackchannelURL = %q
DefaultRoles = ["Guest"]
DefaultTeams = [1]
`, discovery.URL)
	require.NoError(t, client.ReloadOIDC(content))
	require.Equal(t, "SSO", client.OIDC.GetDisplayName())
	require.Equal(t, site.Issuer, client.OIDC.SsoAddr)
	require.Empty(t, client.OIDC.DefaultRoles)
	require.Empty(t, client.OIDC.DefaultTeams)

	require.Error(t, client.ReloadOIDC(content+"SsoAddr = 'https://other.example.invalid'"))
	require.Empty(t, client.OIDC.GetDisplayName())
	require.NoError(t, client.ReloadOIDC(content))
	discovery.Close()
	require.Error(t, client.ReloadOIDC(content))
	require.False(t, client.OIDC.Enable, "failed discovery kept the old verifier enabled")
}

func TestManagedOIDCRecoversOnUnchangedConfig(t *testing.T) {
	const issuer = "https://login.example.invalid"
	var calls atomic.Int32
	var down atomic.Bool
	down.Store(true)
	idp := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`, issuer, issuer+"/auth", issuer+"/token", issuer+"/keys")
	}))
	defer idp.Close()
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, db.AutoMigrate(&models.SsoConfig{}))
	ctx := nctx.NewContext(context.Background(), db, true)
	cfg := models.SsoConfig{Name: "OIDC", UpdateAt: 1, Content: fmt.Sprintf(`Enable = true
DisplayName = "managed"
ClientId = "lan"
ClientSecret = "test-secret"
RedirectURL = "https://site.example.invalid/callback"
BackchannelURL = %q`, idp.URL)}
	require.NoError(t, db.Create(&cfg).Error)
	client := &SsoClient{configCache: &memsto.ConfigCache{}, OIDC: &oidcx.SsoClient{}, siteAccess: cconf.SiteAccessConfig{Enable: true, SiteID: "site", Issuer: issuer, ClientID: "remote"}}
	_ = client.reload(ctx)
	require.False(t, client.OIDC.Enable)
	require.EqualValues(t, 1, calls.Load())
	down.Store(false)
	require.NoError(t, client.reload(ctx))
	require.Equal(t, "managed", client.OIDC.GetDisplayName())
	require.NoError(t, client.reload(ctx))
	require.EqualValues(t, 2, calls.Load(), "do not poll a healthy provider")
	down.Store(true)
	require.Error(t, client.ReloadOIDC(cfg.Content))
	require.NoError(t, client.ReloadOIDC("Enable = false"))
	down.Store(false)
	require.NoError(t, client.reload(ctx))
	require.False(t, client.OIDC.Enable, "explicit disable must cancel pending discovery")
	require.EqualValues(t, 3, calls.Load())
}

func TestManagedOIDCCallbackOrigin(t *testing.T) {
	site := cconf.SiteAccessConfig{Enable: true, SiteID: "site", Issuer: "https://id.example.invalid", ClientID: "remote"}
	for _, validate := range []func(oidcx.Config) (oidcx.Config, error){
		pairedOIDCConfig,
		func(cfg oidcx.Config) (oidcx.Config, error) { return loginOIDCConfig(site, cfg) },
	} {
		cfg := oidcx.Config{Enable: true, SsoAddr: site.Issuer, ClientId: "lan", ClientSecret: "test-secret"}
		for _, redirect := range []string{"http://192.168.0.152:30307/callback", "http://10.0.0.5/callback", "https://site.example.invalid/callback"} {
			cfg.RedirectURL = redirect
			got, err := validate(cfg)
			require.NoError(t, err, redirect)
			require.Equal(t, redirect, got.RedirectURL)
		}
		for _, redirect := range []string{
			"http://site.example.invalid/callback", "http://203.0.113.5/callback", "ftp://192.168.1.2/callback",
			"http://user@192.168.1.2/callback", "http://192.168.1.2/login", "http://192.168.1.2/callback?x=1",
			"https://site.example.invalid/", "https://site.example.invalid/login", "https://site.example.invalid/callback?user=other", "https://site.example.invalid/callback#test",
		} {
			cfg.RedirectURL = redirect
			_, err := validate(cfg)
			require.Error(t, err, redirect)
		}
	}
}

func TestPairedLoginSeparatesRemoteAndLANClients(t *testing.T) {
	const issuer = "https://sso.example.test"
	down := atomic.Bool{}
	down.Store(true)
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if down.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q,"userinfo_endpoint":%q}`, issuer, issuer+"/auth", issuer+"/token", issuer+"/keys", issuer+"/info")
	}))
	defer provider.Close()
	client := &SsoClient{automaticSite: true, siteAccess: cconf.SiteAccessConfig{Enable: true}}
	content := fmt.Sprintf(`Enable=true
ClientId="lan"
ClientSecret="local-fixture"
RedirectURL="https://lan.example.test/callback"
SsoAddr=%q
DefaultRoles=["Admin"]
CoverAttributes=true
BackchannelURL=%q
`, issuer, provider.URL)
	const remote = "https://gateway.example.test/site/v17/callback"
	dual := content + "RemoteClientId='gateway'\nRemoteClientSecret='remote-fixture'"
	require.Error(t, client.ReloadOIDC(dual))
	manual := client.CurrentOIDC()
	require.True(t, manual.DiscoveryPending())
	down.Store(false)
	require.NoError(t, manual.RetryDiscovery())
	require.False(t, manual.CoverAttributes)
	require.Empty(t, manual.DefaultRoles)
	require.Equal(t, "lan", manual.Config.ClientID)
	web := manual.ForSite(issuer, remote)
	require.NotNil(t, web)
	require.Equal(t, "gateway", web.Config.ClientID)
	require.Equal(t, remote, web.Config.RedirectURL)
	require.Nil(t, manual.ForSite(issuer+"/other", remote))
	require.NoError(t, client.ReloadOIDC(content))
	require.True(t, client.CurrentOIDC().Enabled())
	require.Nil(t, client.CurrentOIDC().ForSite(issuer, remote))
	require.Error(t, client.ReloadOIDC(content+"RemoteClientId='lan'\nRemoteClientSecret='other'"))
	require.False(t, client.CurrentOIDC().Enabled())
}
