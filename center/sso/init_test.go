package sso

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"

	"github.com/ccfos/nightingale/v6/pkg/cas"
	"github.com/ccfos/nightingale/v6/pkg/ldapx"
	"github.com/ccfos/nightingale/v6/pkg/oauth2x"
	"github.com/ccfos/nightingale/v6/pkg/oidcx"

	"github.com/BurntSushi/toml"
)

// Init seeds these templates into sso_config and parses them back with
// log.Fatalln on failure, so a malformed one takes the whole center down on
// first start. Parse them here instead.
func TestSeedTemplatesParse(t *testing.T) {
	var ldapConfig ldapx.Config
	if err := toml.Unmarshal([]byte(LDAP), &ldapConfig); err != nil {
		t.Fatalf("parse LDAP template: %v", err)
	}
	var oidcConfig oidcx.Config
	if err := toml.Unmarshal([]byte(OIDC), &oidcConfig); err != nil {
		t.Fatalf("parse OIDC template: %v", err)
	}
	var casConfig cas.Config
	if err := toml.Unmarshal([]byte(CAS), &casConfig); err != nil {
		t.Fatalf("parse CAS template: %v", err)
	}
	var oauth2Config oauth2x.Config
	if err := toml.Unmarshal([]byte(OAuth2), &oauth2Config); err != nil {
		t.Fatalf("parse OAuth2 template: %v", err)
	}
	for name, roles := range map[string][]string{
		"LDAP": ldapConfig.DefaultRoles, "OIDC": oidcConfig.DefaultRoles,
		"CAS": casConfig.DefaultRoles, "OAuth2": oauth2Config.DefaultRoles,
	} {
		if len(roles) != 0 {
			t.Errorf("%s template assigned roles without a site selection: %v", name, roles)
		}
	}
}

// TestOAuth2DefaultTeams covers the whole path a DefaultTeams value takes: the
// TOML kept in sso_config -> oauth2x.Config -> the live SsoClient the login
// callback reads.
func TestOAuth2DefaultTeams(t *testing.T) {
	content := strings.Replace(OAuth2, "Enable = false", "Enable = true", 1)
	content = strings.Replace(content, "DefaultTeams = []", "DefaultTeams = [3, 7]", 1)

	var config oauth2x.Config
	if err := toml.Unmarshal([]byte(content), &config); err != nil {
		t.Fatalf("parse OAuth2 template: %v", err)
	}

	want := []int64{3, 7}
	if !reflect.DeepEqual(config.DefaultTeams, want) {
		t.Fatalf("config.DefaultTeams = %v, want %v", config.DefaultTeams, want)
	}

	client := oauth2x.New(config)
	if got := client.GetDefaultTeams(); !reflect.DeepEqual(got, want) {
		t.Fatalf("GetDefaultTeams() = %v, want %v", got, want)
	}
}

func TestManualOIDCHotSwitch(t *testing.T) {
	const issuer = "https://id.example.test/realms/gva-local"
	const callback = "https://site.example.test/site/v17/callback"
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/realms/gva-local/.well-known/openid-configuration" {
			t.Error("unexpected discovery path")
		}
		_ = json.NewEncoder(w).Encode(map[string]string{"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token", "userinfo_endpoint": issuer + "/user", "jwks_uri": issuer + "/keys"})
	}))
	defer provider.Close()
	var s SsoClient
	cfg := oidcx.Config{Enable: true, SsoAddr: issuer, BackchannelURL: provider.URL, ClientId: "first", ClientSecret: "fixture", RedirectURL: "http://192.168.1.2/callback"}
	for _, id := range []string{"first", "second"} {
		cfg.ClientId = id
		cfg.RemoteClientId, cfg.RemoteClientSecret = "remote-"+id, "remote-secret"
		if err := s.SetOIDC(cfg); err != nil {
			t.Fatal(err)
		}
		manual := s.CurrentOIDC()
		remote := manual.ForSite(issuer, callback)
		if remote == nil || remote.Config.RedirectURL != callback || remote.Config.ClientID != "remote-"+id || remote.Config.ClientSecret != "remote-secret" || manual.Config.ClientID != id || manual.Config.RedirectURL != cfg.RedirectURL || manual.ForSite(issuer+"-other", callback) != nil {
			t.Fatal("wrong manual client or callback")
		}
	}
	stale := s.oidcVersion
	if err := s.SetOIDC(oidcx.Config{}); err != nil {
		t.Fatal(err)
	}
	if err := s.publishOIDC(cfg, &stale); err != nil || s.CurrentOIDC().ForSite(issuer, callback) != nil || s.CurrentOIDC().Enable {
		t.Fatal("stale reload re-enabled SSO")
	}
}
