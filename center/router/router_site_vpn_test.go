package router

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
	"github.com/gin-gonic/gin"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestLANTrustDownloadIsBoundToDisplayedCA(t *testing.T) {
	srv := httptest.NewTLSServer(http.NotFoundHandler())
	defer srv.Close()
	if !srv.Certificate().IsCA {
		t.Fatal("test CA expected")
	}
	expected := string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw}))
	sum := sha256.Sum256(srv.Certificate().Raw)
	fingerprint := hex.EncodeToString(sum[:])
	socket := filepath.Join(t.TempDir(), "trust.sock")
	ln, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	agent := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		inst := sitevpn.Installation{Revision: "test", Access: sitevpn.Access{Version: 1, ExpiresAt: time.Now().Add(time.Hour), IngressCAPEM: expected}, AgentKeyPEM: "unrelated private key"}
		_ = json.NewEncoder(w).Encode(inst)
	})}
	go func() { _ = agent.Serve(ln) }()
	defer agent.Close()
	rt := &Router{}
	rt.Center.SiteVPNSocket = socket
	rt.Center.SiteAccess.Enable = true
	engine := gin.New()
	engine.GET("/ca", rt.siteVPNLANCA)
	for _, hash := range []string{"", strings.Repeat("b", 64), fingerprint} {
		resp := httptest.NewRecorder()
		engine.ServeHTTP(resp, httptest.NewRequest(http.MethodGet, "/ca?fingerprint="+hash, nil))
		if hash == fingerprint {
			if resp.Code != 200 || resp.Body.String() != expected || resp.Header().Get("Cache-Control") != "no-store" {
				t.Fatal("only public CA may be downloaded")
			}
		} else if resp.Code == 200 || resp.Body.Len() > 0 {
			t.Fatal("stale or missing fingerprint accepted")
		}
	}
}

func TestDisconnectedSiteProtectsMappedIdentitiesAndLocalRecovery(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	if err := db.AutoMigrate(&models.SiteAccessUser{}, &models.User{}); err != nil {
		t.Fatal(err)
	}
	for _, row := range []any{
		&models.User{Id: 1, Username: "root"},
		&models.User{Id: 2, Username: "mapped"},
		&models.SiteAccessUser{PersonID: "person", LocalID: 2, Issuer: "https://auth.example.org/realms/gva-local", Subject: "employee", Generated: true},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	rt := &Router{PairedSite: &linkedSite{}, Ctx: nctx.NewContext(context.Background(), db, true)}
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	c.Request = httptest.NewRequest(http.MethodGet, "/api/n9e/self/profile", nil)
	if allowed, _ := rt.siteLANAccess(c, 1, false, 0, true); !allowed {
		t.Fatal("local administrator recovery unavailable")
	}
	for _, managed := range []bool{false, true} {
		if allowed, _ := rt.siteLANAccess(c, 2, managed, 0, true); allowed {
			t.Fatal("site link leaked an unmanaged session after disconnect")
		}
	}
}

func TestDefaultManagedPolicyUsesPairedRuntime(t *testing.T) {
	link := &linkedSite{current: &siteaccess.Managed{Service: &siteaccess.Service{}}}
	rt := &Router{PairedSite: link}
	rt.Center.SiteAccess.Enable = true
	state := func() string {
		return rt.siteVPNRuntimeStatus(sitevpn.Status{Access: &sitevpn.AccessStatus{SiteID: "test", State: "pending"}}).Access.State
	}
	if rt.currentSite() != link.current.Service || state() != "ready" || rt.validLANClient(map[string]any{}) {
		t.Fatal("default managed policy masked automatic site or accepted unbound session")
	}
	link.current = nil
	rec := httptest.NewRecorder()
	engine := gin.New()
	engine.GET("/health", rt.siteAccessHealth)
	engine.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/health", nil))
	if rec.Code != http.StatusServiceUnavailable || rt.browserOIDCEnabled() {
		t.Fatal("disconnected site reported healthy or allowed login")
	}
	rt.Center.SiteAccess.Enable = false
	if state() != "disabled" {
		t.Fatal("opt out must be visible")
	}
	rt.Center.SiteAccess.Enable = true
	rt.Center.SiteAccess.SiteID = "manual"
	if state() != "static" {
		t.Fatal("failed manual site must not be replaced")
	}
}
