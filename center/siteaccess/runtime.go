package siteaccess

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/oidcx"
	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
	"github.com/ccfos/nightingale/v6/storage"
	"gorm.io/gorm"
)

// Runtime's single supervisor owns the listeners. Requests load a complete
// generation atomically, including both clients, without mutating static SSO.
type Runtime struct {
	socket, bind, lanBind, issuerCA string
	defaults                        Config
	db                              *gorm.DB
	cache                           storage.Redis
	native                          http.Handler
	useFiles                        bool
	active                          atomic.Pointer[Managed]
	state                           atomic.Value
}

// Managed couples LAN and remote OIDC configuration to one site's permissions.
type Managed struct {
	Service                *Service
	OIDC                   *oidcx.SsoClient
	LocalOrigin            string
	revision, ingress, lan string
	ctx                    context.Context
	close                  func()
}

func NewRuntime(socket string, defaults Config, db *gorm.DB, cache storage.Redis) *Runtime {
	bind := os.Getenv("N9E_SITE_VPN_ACCESS_BIND")
	if bind == "" {
		bind = "127.0.0.1:9443"
	}
	return &Runtime{socket: socket, defaults: defaults, db: db, cache: cache, bind: bind,
		lanBind: os.Getenv("N9E_SITE_VPN_LAN_BIND"), issuerCA: os.Getenv("N9E_SITE_VPN_SSO_CA_FILE")}
}

func (r *Runtime) Current() *Managed {
	if r != nil {
		if active := r.active.Load(); active != nil && active.ctx.Err() == nil {
			return active
		}
	}
	return nil
}

func (r *Runtime) State(siteID string) string {
	if r == nil {
		return "pending"
	}
	if current := r.Current(); current != nil {
		if current.Service.cfg.SiteID != siteID {
			return "pending"
		}
		if time.Since(time.Unix(current.Service.lastSync.Load(), 0)) >= staleWindow {
			return "sync_failed"
		}
		return "ready"
	}
	if state, ok := r.state.Load().(string); ok {
		return state
	}
	return "pending"
}

func (r *Runtime) QueueAlert(ctx context.Context, alertID, ruleID int64, ids []int64) error {
	if active := r.Current(); active != nil {
		return active.Service.QueueAlert(ctx, alertID, ruleID, ids)
	}
	return nil
}

func (r *Runtime) Start(ctx context.Context, native http.Handler, useFiles bool) {
	r.native, r.useFiles = native, useFiles
	go func() {
		defer r.stop()
		ticker := time.NewTicker(3 * time.Second)
		defer ticker.Stop()
		for {
			r.reconcile(ctx)
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (r *Runtime) stop() {
	if managed := r.active.Swap(nil); managed != nil {
		managed.close()
	}
}

func (r *Runtime) read(ctx context.Context, revision string) (*sitevpn.Installation, bool, error) {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	return sitevpn.PollInstallation(ctx, r.socket, revision)
}

func (r *Runtime) reconcile(ctx context.Context) {
	var revision string
	if cur := r.Current(); cur != nil {
		revision = cur.revision
	}
	inst, changed, err := r.read(ctx, revision)
	if err == nil && !changed {
		return
	}
	if err != nil || inst == nil {
		r.stop()
		r.state.Store("pending")
		return
	}
	r.stop()
	r.state.Store("pending")
	r.state.Store(r.activate(ctx, inst))
}

func (r *Runtime) activate(parent context.Context, inst *sitevpn.Installation) string {
	a := inst.Access
	keys, err := a.ChannelKeys()
	if err != nil || r.db == nil || r.cache == nil || r.native == nil || !validOrigin(a.ControlOrigin) || !validOrigin(a.RemoteOrigin) ||
		!validOrigin(inst.GVAOrigin) || a.SiteID == "" || a.TenantID == "" || a.ClientID == "" || a.LANClientID == "" || a.ClientID == a.LANClientID {
		return "invalid"
	}
	controlCA, ingressCA := x509.NewCertPool(), x509.NewCertPool()
	agent, err := tls.X509KeyPair([]byte(a.AgentCertPEM), []byte(inst.AgentKeyPEM))
	if err != nil || !controlCA.AppendCertsFromPEM([]byte(a.ControlCAPEM)) || !ingressCA.AppendCertsFromPEM([]byte(a.IngressCAPEM)) {
		return "invalid"
	}
	server, err := tls.X509KeyPair([]byte(a.IngressCertPEM), []byte(inst.IngressKeyPEM))
	if err != nil {
		return "invalid"
	}
	issuerTLS := &tls.Config{MinVersion: tls.VersionTLS12}
	if r.issuerCA != "" {
		pem, err := os.ReadFile(r.issuerCA)
		issuerTLS.RootCAs = x509.NewCertPool()
		if err != nil || !issuerTLS.RootCAs.AppendCertsFromPEM(pem) {
			return "issuer_failed"
		}
	}
	issuer := sitevpn.SiteClient(r.socket, inst.Revision, sitevpn.Issuer, a.Issuer, issuerTLS)
	hub := sitevpn.SiteClient(r.socket, inst.Revision, sitevpn.Control, a.ControlOrigin, &tls.Config{
		MinVersion: tls.VersionTLS12, RootCAs: controlCA, Certificates: []tls.Certificate{agent},
	})
	ctx, cancel := context.WithDeadline(parent, a.ExpiresAt)
	var ingress, lan *http.Server
	closeService := func() {
		cancel()
		if ingress != nil {
			_ = ingress.Close()
		}
		if lan != nil {
			_ = lan.Close()
		}
		hub.CloseIdleConnections()
		issuer.CloseIdleConnections()
	}
	published := false
	defer func() {
		if !published {
			closeService()
		}
	}()
	newClient := func(id, secret, path string) (*oidcx.SsoClient, error) {
		return oidcx.NewSite(oidcx.Config{Enable: true, DisplayName: "致慧云端", SsoAddr: a.Issuer, ClientId: id, ClientSecret: secret,
			RedirectURL: a.RemoteOrigin + path, Scopes: []string{"openid"}}, issuer)
	}
	web, err := newClient(a.ClientID, a.ClientSecret, prefix+"/callback")
	if err != nil {
		return "issuer_failed"
	}
	browser, err := newClient(a.LANClientID, a.LANClientSecret, "/callback")
	if err != nil {
		return "issuer_failed"
	}
	cfg := Config{Enable: true, SiteID: a.SiteID, TenantID: a.TenantID, SiteName: a.SiteName, ControlOrigin: a.ControlOrigin, RemoteOrigin: a.RemoteOrigin,
		Issuer: a.Issuer, ClientID: a.ClientID, LANBrandedLogin: true, LANAdminOrigin: a.LocalOrigin, Bind: r.bind,
		LANEmergencyUsers: r.defaults.LANEmergencyUsers, AllowLANReadonlyGrace: r.defaults.AllowLANReadonlyGrace,
		AlertPush: len(keys["notify"]) > 0 && r.defaults.AlertPush}
	if len(keys["mobile"]) > 0 {
		cfg.GVALocalMobileIssuer = inst.GVAOrigin + "/api/site-wechat/local"
		cfg.CustomerMobileRole = r.defaults.CustomerMobileRole
		cfg.CustomerMobileTeam = r.defaults.CustomerMobileTeam
	}
	service := &Service{cfg: cfg, db: r.db, cache: r.cache, keys: keys, client: hub, oidc: web}
	service.BindNative(r.native)
	// Require a current authenticated snapshot, even after a fast re-pair
	// where a previous DB projection might still be inside the freshness window.
	if err := service.sync(ctx); err != nil {
		return "sync_failed"
	}
	_, changed, err := r.read(ctx, inst.Revision)
	if err != nil || changed {
		return "pending"
	}
	managed := &Managed{Service: service, OIDC: browser, LocalOrigin: a.LocalOrigin, revision: inst.Revision, ctx: ctx, close: closeService}
	ingress, managed.ingress, err = service.serveIngress(r.useFiles, server, ingressCA)
	if err != nil {
		return "ingress_failed"
	}
	if r.lanBind != "" {
		origin, _ := url.Parse(a.RemoteOrigin)
		lan, managed.lan, err = serveTLS(r.lanBind, lanHandler(origin, r.native), &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{server}})
		if err != nil {
			return "lan_failed"
		}
	}
	if ctx.Err() != nil {
		return "pending"
	}
	r.active.Store(managed)
	service.start(ctx, true)
	published = true
	return "ready"
}

// This optional LAN listener serves the fixed native application over TLS.
// It is separate from the VPN relay and never trusts forwarded identity headers.
func lanHandler(origin *url.URL, native http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.TLS == nil || !strings.EqualFold(req.TLS.ServerName, origin.Hostname()) || !strings.EqualFold(req.Host, origin.Host) {
			w.WriteHeader(http.StatusMisdirectedRequest)
			return
		}
		for _, h := range []string{"Forwarded", "X-Forwarded-For", "X-Real-Ip", "X-Forwarded-Proto", "X-Forwarded-Host"} {
			req.Header.Del(h)
		}
		native.ServeHTTP(w, req)
	})
}
