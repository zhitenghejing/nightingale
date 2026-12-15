package siteaccess

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestSiteAccessBackchannelPreservesIssuerAndCallback(t *testing.T) {
	s, snapshot, actor := fixture(t)
	var unavailable atomic.Bool
	issuer := s.cfg.Issuer
	discovery := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" || "https://"+r.Host != issuer {
			http.NotFound(w, r)
			return
		}
		if unavailable.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"issuer":%q,"authorization_endpoint":%q,"token_endpoint":%q,"jwks_uri":%q}`, issuer, issuer+"/auth", issuer+"/token", issuer+"/keys")
	}))
	defer discovery.Close()
	tlsFixture := httptest.NewTLSServer(http.NotFoundHandler())
	defer tlsFixture.Close()
	pair := tlsFixture.TLS.Certificates[0]
	key, err := x509.MarshalPKCS8PrivateKey(pair.PrivateKey)
	require.NoError(t, err)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, data, 0600))
		return path
	}
	cfg := s.cfg
	cfg.ControlOrigin = "https://control.example.invalid"
	cfg.ClientCertFile = write("cert.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pair.Certificate[0]}))
	cfg.ClientKeyFile = write("key.pem", pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: key}))
	cfg.GatewayKeyFile = write("gateway.key", []byte(randomToken()))
	cfg.OIDCSecretFile = write("client.secret", []byte(randomToken()))
	cfg.Issuer, cfg.ClientID, cfg.OIDCBackchannelURL = issuer, "remote", discovery.URL
	site, err := New(cfg, s.db, s.cache)
	require.NoError(t, err)
	require.Equal(t, issuer+"/auth", site.oidc.Config.Endpoint.AuthURL)
	require.Equal(t, cfg.RemoteOrigin+prefix+"/callback", site.oidc.Config.RedirectURL)
	// A temporary IdP outage must not permanently turn off an enrolled
	// site's roster sync. Withhold remote Web readiness until discovery recovers.
	unavailable.Store(true)
	recovering, err := New(cfg, s.db, s.cache)
	require.NoError(t, err)
	require.False(t, recovering.oidc.Enable)
	snapshot.Version++
	ack, err := recovering.apply(context.Background(), snapshot, time.Now())
	require.NoError(t, err)
	require.NotContains(t, ack.ReadyGrantIDs, "grant-1")
	require.Contains(t, ack.ReadyGrantIDs, "grant-2")
	_, err = recovering.authorize(context.Background(), s.db, actor, time.Now(), false)
	require.ErrorIs(t, err, errForbidden)
	unavailable.Store(false)
	acks := make(chan acknowledgment, 1)
	recovery := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			_ = json.NewEncoder(w).Encode(snapshot)
			return
		}
		var ready acknowledgment
		if err := json.NewDecoder(r.Body).Decode(&ready); err != nil {
			http.Error(w, "invalid ack", http.StatusBadRequest)
			return
		}
		acks <- ready
	}))
	defer recovery.Close()
	recovering.cfg.ControlOrigin = recovery.URL
	require.NoError(t, recovering.sync(context.Background()))
	require.True(t, recovering.oidc.Enable)
	select {
	case ack := <-acks:
		require.Contains(t, ack.ReadyGrantIDs, "grant-1")
	default:
		t.Fatal("sync returned without acknowledging the recovered Web grant")
	}
	_, err = recovering.authorize(context.Background(), s.db, actor, time.Now(), false)
	require.NoError(t, err)
	cfg.OIDCBackchannelURL = "http://192.0.2.1:18080"
	_, err = New(cfg, s.db, s.cache)
	require.ErrorContains(t, err, "loopback")
}
