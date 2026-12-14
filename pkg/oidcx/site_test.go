package oidcx

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestSiteDiscoveryPinsAllEndpointsToIssuer(t *testing.T) {
	for _, bad := range []string{"", "authorization_endpoint", "token_endpoint", "userinfo_endpoint", "jwks_uri"} {
		t.Run("external_"+bad, func(t *testing.T) {
			service := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				issuer := "https://" + r.Host + "/realms/gva-local"
				meta := map[string]string{"issuer": issuer, "authorization_endpoint": issuer + "/auth", "token_endpoint": issuer + "/token", "userinfo_endpoint": issuer + "/userinfo", "jwks_uri": issuer + "/keys"}
				if bad != "" {
					meta[bad] = "https://other.example.test/token"
				}
				w.Header().Set("Content-Type", "application/json")
				_ = json.NewEncoder(w).Encode(meta)
			}))
			defer service.Close()
			cfg := Config{Enable: true, SsoAddr: service.URL + "/realms/gva-local", ClientId: "lan", ClientSecret: "test", RedirectURL: "https://site.example.test/callback"}
			idp, err := NewSite(cfg, service.Client())
			if bad != "" {
				if err == nil {
					t.Fatal("accepted out-of-realm endpoint")
				}
			} else if err != nil || idp.Config.Endpoint.AuthURL != cfg.SsoAddr+"/auth" || idp.Config.ClientID != "lan" {
				t.Fatalf("failed trusted discovery %v", err)
			}
		})
	}
}
