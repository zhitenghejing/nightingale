package provider

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
	"github.com/glebarez/sqlite"
	"gorm.io/gorm"
)

func TestPlatform20VPNDeliveryAndRetry(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("site connector uses a Unix socket")
	}
	t.Setenv(sitevpn.SocketEnv, "")
	const gateway = "10.23.0.1:9444"
	token := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("v", 32)))
	var calls atomic.Int32
	socket := filepath.Join(t.TempDir(), "vpn.sock")
	listener, err := net.Listen("unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	connector := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.Host != gateway || r.RequestURI != sitevpn.AlertPath || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("unexpected connector request")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		calls.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	connector.Listener.Close()
	connector.Listener = listener
	connector.Start()
	defer connector.Close()

	req := platform20TestRequest(connector, token, &models.AlertCurEvent{Id: 17, Severity: 2, IsRecovered: true})
	req.HttpClient = &http.Client{Transport: &http.Transport{DialContext: func(context.Context, string, string) (net.Conn, error) {
		t.Error("VPN delivery attempted to use the host network")
		return nil, errors.New("unexpected direct dial")
	}}}
	cfg := platform20Config(req.Config)
	cfg.Endpoint = "http://" + gateway + sitevpn.AlertPath
	ctx := sitevpn.WithAlertSocket(context.Background(), socket)
	if result := (&Platform20Provider{}).Notify(ctx, req); result.Err != nil || calls.Load() != 1 {
		t.Fatalf("interactive VPN delivery failed: %v", result.Err)
	}

	// A legacy HTTPS gateway must not fall back to a direct connection while
	// the connector is unavailable. Its queued recovery uses the same socket.
	cfg.Endpoint = "https://" + gateway + sitevpn.AlertPath
	req.Config.ID, req.NotifyRuleId = 2, 8
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "vpn.db")), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	sql, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	defer sql.Close()
	if err := db.AutoMigrate(&models.NotifyChannelConfig{}, &models.NotifyRule{}, &models.Platform20Retry{}, &models.NotificationRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := db.Create(req.Config).Error; err != nil {
		t.Fatal(err)
	}
	if err := db.Create(&models.NotifyRule{ID: 8, Enable: true, NotifyConfigs: []models.NotifyConfig{{ChannelID: 2}}}).Error; err != nil {
		t.Fatal(err)
	}
	c := nctx.NewContext(context.Background(), db, true)
	if result := DeliverPlatform20(c, req); result.Err == nil || !strings.Contains(result.Err.Error(), Platform20Queued) || calls.Load() != 1 {
		t.Fatalf("expected deferred VPN delivery: %v", result.Err)
	}
	worker := platform20Worker{center: c.WithContext(ctx), client: func(*models.NotifyChannelConfig) (*http.Client, error) { return req.HttpClient, nil }}
	if err := worker.drain(time.Now().Add(time.Minute).Unix()); err != nil {
		t.Fatal(err)
	}
	var pending int64
	if err := db.Model(&models.Platform20Retry{}).Count(&pending).Error; err != nil || pending != 0 || calls.Load() != 2 {
		t.Fatalf("VPN retry requests=%d pending=%d err=%v", calls.Load(), pending, err)
	}
}

func TestPlatform20RecoveryAfterRestart(t *testing.T) {
	var requests atomic.Int32
	var available atomic.Bool
	const incident = "99574329-78c1-48b5-922b-a66821c7280d"
	token := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("q", 32)))
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		var event models.AlertCurEvent
		if json.NewDecoder(r.Body).Decode(&event) != nil || !event.IsRecovered || event.IncidentID != incident || event.RecoverTime != 1700000100 || event.TagsMap["ident"] != "host" || r.Header.Get("Authorization") != "Bearer "+token {
			t.Error("wrong recovery or target")
		}
		if !available.Load() {
			w.WriteHeader(503)
			return
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	req := platform20TestRequest(server, token, &models.AlertCurEvent{Id: 17, IncidentID: incident, IsRecovered: true, RecoverTime: 1700000100, Severity: 2, TagsJSON: []string{"ident=host", "private=excluded"}})
	req.NotifyRuleId = 8
	req.Config.ID = 2
	file := filepath.Join(t.TempDir(), "retry.db")
	open := func() *nctx.Context {
		db, err := gorm.Open(sqlite.Open(file), &gorm.Config{})
		if err != nil {
			t.Fatal(err)
		}
		return nctx.NewContext(context.Background(), db, true)
	}
	c := open()
	if err := c.DB.AutoMigrate(&models.NotifyChannelConfig{}, &models.NotifyRule{}, &models.Platform20Retry{}, &models.NotificationRecord{}); err != nil {
		t.Fatal(err)
	}
	if err := c.DB.Create(req.Config).Error; err != nil {
		t.Fatal(err)
	}
	if err := c.DB.Create(&models.NotifyRule{ID: 8, Enable: true, NotifyConfigs: []models.NotifyConfig{{ChannelID: 2}}}).Error; err != nil {
		t.Fatal(err)
	}
	if result := DeliverPlatform20(c, req); result.Err == nil || requests.Load() != 4 {
		t.Fatalf("expected four failed attempts: %+v", result)
	}
	sql, _ := c.DB.DB()
	sql.Close()
	c = open()
	sql, _ = c.DB.DB()
	defer sql.Close()
	available.Store(true)
	worker := platform20Worker{center: c, client: func(*models.NotifyChannelConfig) (*http.Client, error) { return server.Client(), nil }}
	now := time.Now().Add(time.Minute).Unix()
	for i := 0; i < 2; i++ {
		if err := worker.drain(now + int64(i)*300); err != nil {
			t.Fatal(err)
		}
	}
	if requests.Load() != 5 {
		t.Fatalf("wanted exactly one automatic recovery after restart, got %d attempts", requests.Load())
	}
	var record models.NotificationRecord
	if err := c.DB.Where("event_id=? AND status=?", 17, models.NotiStatusSuccess).First(&record).Error; err != nil {
		t.Fatalf("missing delivery record: %v", err)
	}
}

func TestPlatform20RetryBackoffAndCancellation(t *testing.T) {
	var requests atomic.Int32
	var status atomic.Int32
	status.Store(http.StatusTooManyRequests)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		w.WriteHeader(int(status.Load()))
	}))
	defer server.Close()
	token := base64.RawURLEncoding.EncodeToString([]byte(strings.Repeat("k", 32)))
	req := platform20TestRequest(server, token, &models.AlertCurEvent{Id: 17, Severity: 2})
	req.Config.ID = 2
	db, err := gorm.Open(sqlite.Open(filepath.Join(t.TempDir(), "retries.db")), &gorm.Config{})
	check := func(err error) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
	}
	check(err)
	sql, err := db.DB()
	check(err)
	defer sql.Close()
	c := nctx.NewContext(context.Background(), db, true)
	check(db.AutoMigrate(&models.NotifyChannelConfig{}, &models.NotifyRule{}, &models.Platform20Retry{}, &models.NotificationRecord{}))
	check(db.Create(req.Config).Error)
	check(db.Create(&models.NotifyRule{ID: 8, Enable: true, NotifyConfigs: []models.NotifyConfig{{ChannelID: 2}}}).Error)
	in := Platform20Submission{ChannelID: 2, NotifyRuleID: 8, TargetHash: targetFingerprint(platform20Config(req.Config)), Event: json.RawMessage(`{"id":17,"severity":2,"token":"not allowed","tags_map":{"secret":"not allowed"}}`)}
	check(RegisterPlatform20Retry(c, in))
	check(RegisterPlatform20Retry(c, in))
	pending := func() models.Platform20Retry {
		t.Helper()
		var jobs []models.Platform20Retry
		check(db.Find(&jobs).Error)
		if len(jobs) != 1 || strings.Contains(jobs[0].Payload, "not allowed") || strings.Contains(jobs[0].Payload, token) {
			t.Fatal("expected one sanitized retry")
		}
		return jobs[0]
	}
	worker := platform20Worker{center: c, client: func(*models.NotifyChannelConfig) (*http.Client, error) { return server.Client(), nil }}
	job := pending()
	check(worker.drain(job.NextAttempt - 1))
	if requests.Load() != 0 {
		t.Fatal("early retry")
	}
	check(worker.drain(job.NextAttempt))
	next := pending()
	if next.Attempts != 1 || next.NextAttempt-job.NextAttempt != 30 || requests.Load() != 1 {
		t.Fatal("missing backoff on 429")
	}
	status.Store(http.StatusUnauthorized)
	check(worker.drain(next.NextAttempt))
	check(worker.drain(next.NextAttempt + 300))
	if requests.Load() != 2 {
		t.Fatal("retried after permanent failure")
	}
	check(RegisterPlatform20Retry(c, in))
	check(db.Model(&models.NotifyChannelConfig{}).Where("id = 2").Update("enable", false).Error)
	check(worker.drain(pending().NextAttempt))
	if requests.Load() != 2 || RegisterPlatform20Retry(c, in) == nil {
		t.Fatal("disabled destination was still eligible")
	}
	var count int64
	check(db.Model(&models.Platform20Retry{}).Count(&count).Error)
	if count != 0 {
		t.Fatal("terminal job remains pending")
	}
	check(db.Model(&models.NotificationRecord{}).Where("status = ?", models.NotiStatusFailure).Count(&count).Error)
	if count != 2 {
		t.Fatalf("missing terminal failure audit records: %d", count)
	}
}
