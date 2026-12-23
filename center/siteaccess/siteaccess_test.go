package siteaccess

import (
	"bytes"
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/alicebob/miniredis/v2"
	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
	"github.com/redis/go-redis/v9"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func fixture(t *testing.T) (*Service, Snapshot, Actor) {
	t.Helper()
	service, snapshot, actor := unsyncedFixture(t)
	ack, err := service.apply(context.Background(), snapshot, time.Now())
	if err != nil || strings.Join(ack.ReadyGrantIDs, ",") != "grant-1,grant-2,grant-3" {
		t.Fatalf("apply: %v %+v", err, ack)
	}
	return service, snapshot, actor
}

func unsyncedFixture(t *testing.T) (*Service, Snapshot, Actor) {
	t.Helper()
	db, err := gorm.Open(sqlite.Open("file:"+randomToken()+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatal(err)
	}
	pool, err := db.DB()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = pool.Close() })
	if err := db.AutoMigrate(
		&models.SiteAccessProjection{}, &models.SiteAccessUser{}, &models.SiteAccessAudit{}, &models.SiteAccessEvent{},
		&models.User{}, &models.Role{}, &models.RoleOperation{}, &models.UserGroup{}, &models.UserGroupMember{},
		&models.BusiGroup{}, &models.BusiGroupMember{}, &models.Target{}, &models.TargetBusiGroup{}, &models.AlertCurEvent{},
	); err != nil {
		t.Fatal(err)
	}
	for _, record := range []any{
		&models.UserGroup{Id: 1, Name: "default", CreateBy: "root"},
		&models.UserGroup{Id: 7, Name: "renamed staff", CreateBy: cconf.EmployeeTeamOwner},
		&models.BusiGroupMember{BusiGroupId: 1, UserGroupId: 7, PermFlag: "ro"},
		&models.Role{Name: cconf.EmployeeRole},
		&models.BusiGroupMember{BusiGroupId: 1, UserGroupId: 1, PermFlag: "rw"},
		&models.BusiGroup{Id: 1, Name: "permitted"}, &models.BusiGroup{Id: 2, Name: "unapproved"},
		&models.AlertCurEvent{Id: 1, RuleName: "known", GroupId: 1, PromQl: "do not expose"},
		&models.AlertCurEvent{Id: 2, RuleName: "secret", GroupId: 2},
		&models.Target{Id: 1, Ident: "device1", Note: "prior", UpdateAt: 1},
		&models.Target{Id: 2, Ident: "device2", Note: "secret"},
		&models.Target{Id: 3, Ident: "unassigned"},
		&models.TargetBusiGroup{TargetIdent: "device1", GroupId: 1}, &models.TargetBusiGroup{TargetIdent: "device2", GroupId: 2},
	} {
		if err := db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	cache := redis.NewClient(&redis.Options{Addr: miniredis.RunT(t).Addr()})
	t.Cleanup(func() { _ = cache.Close() })
	service := &Service{
		cfg: Config{SiteID: "site-1", TenantID: "tenant-1", RemoteOrigin: "https://site.example.invalid", Issuer: "https://id.example.invalid", SiteName: "test"},
		db:  db, cache: cache, keys: map[string][]byte{"web": bytes.Repeat([]byte{1}, 32), "mobile": bytes.Repeat([]byte{2}, 32), "notify": bytes.Repeat([]byte{3}, 32)},
	}
	now := time.Now()
	person := Person{ID: "person-1", Issuer: service.cfg.Issuer, Subject: "stable-1", Name: "Engineer", Kind: "engineer", Active: true}
	grants := []Grant{
		{ID: "grant-1", PersonID: person.ID, Channel: "web", Version: 1, StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), GroupIDs: []int64{1}, Active: true},
		{ID: "grant-2", PersonID: person.ID, Channel: "mobile", Version: 1, StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), GroupIDs: []int64{1}, Active: true},
		{ID: "grant-3", PersonID: person.ID, Channel: "notify", Version: 1, StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), GroupIDs: []int64{1}, Active: true},
	}
	snapshot := Snapshot{SiteID: service.cfg.SiteID, TenantID: service.cfg.TenantID, Version: 1, People: []Person{person}, Grants: grants}
	actor := Actor{Issuer: person.Issuer, Subject: person.Subject, SiteID: snapshot.SiteID, TenantID: snapshot.TenantID,
		PersonID: person.ID, GrantID: grants[0].ID, Version: 1, Channel: "web", RequestID: "trace-1"}
	return service, snapshot, actor
}

func TestMachineChannelsDoNotProvisionWebRoles(t *testing.T) {
	s, snap, web := unsyncedFixture(t)
	snap.People[0].Username = "remote"
	snap.Grants = snap.Grants[1:]
	apply := func() []string {
		t.Helper()
		snap.Version++
		ack, err := s.apply(context.Background(), snap, time.Now())
		require.NoError(t, err)
		return ack.ReadyGrantIDs
	}
	require.ElementsMatch(t, []string{"grant-2", "grant-3"}, apply())
	var roles []string
	require.NoError(t, s.db.Model(&models.Role{}).Pluck("name", &roles).Error)
	require.NotContains(t, roles, "v17-maintainer")
	var user models.User
	require.NoError(t, s.db.First(&user, "username = ?", "ZT_remote").Error)
	require.Empty(t, user.Roles)

	r := gin.New()
	s.Register(r, nil)
	mobile, notify := web, web
	mobile.Channel, mobile.GrantID = "mobile", "grant-2"
	notify.Channel, notify.GrantID = "notify", "grant-3"
	getTarget := func(id string, status int) {
		t.Helper()
		serve(t, r, newRequest(t, s, mobile, "GET", prefix+"/machine/mobile/targets/"+id, "", ""), status)
	}
	getTarget("1", http.StatusOK)
	getTarget("2", http.StatusNotFound)
	ctx := nctx.NewContext(context.Background(), s.db, true)
	require.NoError(t, user.UpdateDisabled(ctx, models.UserDisabled, "root"))
	getTarget("1", http.StatusForbidden)
	require.NoError(t, user.UpdateDisabled(ctx, models.UserEnabled, "root"))
	getTarget("1", http.StatusOK)
	eligibility := serve(t, r, newRequest(t, s, notify, "POST", prefix+"/machine/notify/eligibility", `{"alertId":1}`, ""), http.StatusOK)
	require.Contains(t, string(eligibility), `"eligible":true`)
	_, err := s.authorize(context.Background(), s.db, web, time.Now(), false)
	require.ErrorIs(t, err, errForbidden)
	snap.Grants[0].Active = false
	require.Equal(t, []string{"grant-3"}, apply())
	getTarget("1", http.StatusForbidden)
	user.Roles, user.UpdateBy = "Custom", "root"
	require.NoError(t, user.UpdateAllFields(ctx))
	require.Empty(t, apply(), "an explicit site role still governs channel access")
	user.Roles = ""
	require.NoError(t, user.UpdateAllFields(ctx))
	require.Empty(t, apply(), "clearing local permissions must not restore the initial channel reads")
}

func TestSyncRetainsSiteRoleChanges(t *testing.T) {
	s, snapshot, _ := fixture(t)
	if err := s.db.Where("role_name = ? AND operation = ?", managedRole, opNote).Delete(&models.RoleOperation{}).Error; err != nil {
		t.Fatal(err)
	}
	snapshot.Version++
	ack, err := s.apply(context.Background(), snapshot, time.Now())
	if err != nil || !strings.Contains(strings.Join(ack.ReadyGrantIDs, ","), "grant-1") {
		t.Fatalf("site Web authorization lost after a menu permission change: %+v %v", ack, err)
	}
	var count int64
	if err := s.db.Model(&models.RoleOperation{}).Where("role_name = ? AND operation = ?", managedRole, opNote).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("sync restored a site administrator's removed permission: count=%d error=%v", count, err)
	}
}

func TestManagedEngineerOIDCSource(t *testing.T) {
	s, snapshot, _ := fixture(t)
	var old models.User
	if err := s.db.Where("roles = ?", managedRole).First(&old).Error; err != nil || old.Belong != "OIDC" {
		t.Fatalf("legacy Web engineer source = %q, err = %v", old.Belong, err)
	}
	if err := s.db.Create(&models.Role{Name: cconf.MaintainerRole}).Error; err != nil {
		t.Fatal(err)
	}
	eng := Person{ID: "new", Issuer: s.cfg.Issuer, Subject: "new-sub", Username: "wangwu", Name: "王五", Kind: "engineer", Active: true}
	web := snapshot.Grants[0]
	web.ID, web.PersonID, web.WebScope, web.GroupIDs = "new-web", eng.ID, localWebScope, nil
	snapshot.People = append(snapshot.People, eng)
	snapshot.Grants = append(snapshot.Grants, web)
	snapshot.Version++
	if _, err := s.apply(context.Background(), snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	var user models.User
	if err := s.db.Where("username = ?", "ZT_wangwu").First(&user).Error; err != nil ||
		user.Belong != "OIDC" || user.Nickname != eng.Name || user.Roles != cconf.MaintainerRole {
		t.Fatalf("unexpected managed engineer: source=%q roles=%q err=%v", user.Belong, user.Roles, err)
	}
	if err := s.db.Where("group_id = ? AND user_id = ?", 1, user.Id).First(&models.UserGroupMember{}).Error; err != nil {
		t.Fatal(err)
	}
	if _, _, err := s.LocalEmployee(context.Background(), eng.Issuer, eng.Subject); err == nil {
		t.Fatal("engineer admitted as an employee based on account source")
	}
}

func TestCustomerWebUsesExistingLocalBusinessGroup(t *testing.T) {
	s, snapshot, actor := fixture(t)
	ctx := context.Background()
	now := time.Now()
	user := models.User{Username: "site-customer", Roles: managedRole}
	group := models.UserGroup{Name: "site-customers"}
	for _, record := range []any{&user, &group} {
		if err := s.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, record := range []any{&models.UserGroupMember{GroupId: group.Id, UserId: user.Id},
		&models.BusiGroupMember{BusiGroupId: 1, UserGroupId: group.Id, PermFlag: "ro"}} {
		if err := s.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	person := Person{ID: "site-customer", Issuer: actor.Issuer, Subject: "customer-subject", Kind: "employee", Active: true, LocalUsername: user.Username}
	grant := Grant{ID: "customer-web", PersonID: person.ID, Channel: "web", Version: 1, StartsAt: now.Add(-time.Minute),
		EndsAt: now.Add(time.Hour), GroupIDs: []int64{1}, Active: true}
	snapshot.Version++
	snapshot.People = append(snapshot.People, person)
	snapshot.Grants = append(snapshot.Grants, grant)
	ack, err := s.apply(ctx, snapshot, now)
	if err != nil || !strings.Contains(strings.Join(ack.ReadyGrantIDs, ","), grant.ID) {
		t.Fatalf("customer grant not ready: %+v, %v", ack, err)
	}
	actor.PersonID, actor.Subject, actor.GrantID = person.ID, person.Subject, grant.ID
	access, err := s.authorize(ctx, s.db, actor, now, false)
	if err != nil || access.user.Id != user.Id {
		t.Fatalf("customer web grant: %v", err)
	}
	read, err := access.groups(ctx, s.db, opTargets, false)
	if err != nil || len(read) != 1 || read[0] != 1 {
		t.Fatalf("customer read scope: %v, %v", read, err)
	}
	write, err := access.groups(ctx, s.db, opNote, true)
	if err != nil || len(write) != 0 {
		t.Fatalf("customer unexpectedly obtained write scope: %v, %v", write, err)
	}
	actor.Version++
	if _, err := s.authorize(ctx, s.db, actor, now, false); !errors.Is(err, errForbidden) {
		t.Fatalf("stale grant accepted: %v", err)
	}
}

func TestCustomerGrantBeforeFirstEmployeeLogin(t *testing.T) {
	for _, tc := range []struct {
		name, channel, directory, login, want string
	}{
		{"directory", "web", "songqi", "other", "songqi"},
		{"verified", "mobile", "", "songqi", "songqi"},
		{"legacy", "mobile", "", "", legacySiteName("new-customer")},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s, snapshot, _ := fixture(t)
			ctx, now := context.Background(), time.Now()
			p := Person{ID: "new-customer", Issuer: s.cfg.Issuer, Subject: "new-customer", Name: "宋七", Username: tc.directory, Kind: "employee", Active: true}
			g := Grant{ID: "new-grant", PersonID: p.ID, Channel: tc.channel, Version: 1,
				StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), GroupIDs: []int64{1}, Active: true}
			snapshot.People = append(snapshot.People, p)
			snapshot.Grants = append(snapshot.Grants, g)
			sync := func() acknowledgment {
				t.Helper()
				snapshot.Version++
				ack, err := s.apply(ctx, snapshot, now)
				require.NoError(t, err)
				return ack
			}
			require.NotContains(t, sync().ReadyGrantIDs, g.ID)
			require.NotContains(t, sync().ReadyGrantIDs, g.ID)
			var link models.SiteAccessUser
			require.NoError(t, s.db.First(&link, "person_id = ?", p.ID).Error)
			var user models.User
			require.NoError(t, s.db.First(&user, link.LocalID).Error)
			require.Empty(t, user.Roles)
			teams := func() []int64 {
				t.Helper()
				var ids []int64
				require.NoError(t, s.db.Model(&models.UserGroupMember{}).Where("user_id = ?", link.LocalID).Pluck("group_id", &ids).Error)
				return ids
			}
			require.Empty(t, teams())
			if p.Username == "" && tc.login != "" {
				duplicate := models.User{Username: "taken"}
				require.NoError(t, s.db.Create(&duplicate).Error)
				for _, reserved := range []string{"taken", "ZT_reserved", "root"} {
					_, _, err := s.LoginEmployee(ctx, p.Issuer, p.Subject, reserved)
					require.ErrorIs(t, err, errIdentityMapping)
				}
				require.Empty(t, teams())
			}
			u, _, err := s.LoginEmployee(ctx, p.Issuer, p.Subject, tc.login)
			require.NoError(t, err)
			require.Equal(t, link.LocalID, u.Id)
			require.Equal(t, tc.want, u.Username)
			require.Equal(t, cconf.EmployeeRole, u.Roles)
			require.Equal(t, []int64{7}, teams())
			if tc.channel == "web" {
				require.Contains(t, sync().ReadyGrantIDs, g.ID)
			}
			require.NoError(t, s.db.Model(&user).Update("roles", "").Error)
			require.NoError(t, s.db.Where("user_id = ?", link.LocalID).Delete(&models.UserGroupMember{}).Error)
			require.NotContains(t, sync().ReadyGrantIDs, g.ID)
			u, _, err = s.LoginEmployee(ctx, p.Issuer, p.Subject, "songqi")
			require.NoError(t, err)
			require.Equal(t, tc.want, u.Username)
			require.Empty(t, u.Roles)
			require.Empty(t, teams())
		})
	}
}

func TestCustomerGrantCannotUseEngineerOrLocalMobileLogin(t *testing.T) {
	s, snapshot, actor := fixture(t)
	ctx, now := context.Background(), time.Now()
	s.cfg.GVALocalMobileIssuer = "https://console.example.org/api/site-wechat/local"
	p := Person{ID: "customer", Issuer: s.cfg.Issuer, Subject: "customer", Kind: "employee", Active: true}
	g := Grant{ID: "wrong-scope", PersonID: p.ID, Channel: "web", WebScope: localWebScope, Version: 1,
		StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), Active: true}
	snapshot.People = append(snapshot.People, p)
	snapshot.Grants = append(snapshot.Grants, g)
	actor.PersonID, actor.Subject, actor.GrantID = p.ID, p.Subject, g.ID
	for _, issuer := range []string{s.cfg.Issuer, s.cfg.GVALocalMobileIssuer} {
		snapshot.Version++
		snapshot.People[len(snapshot.People)-1].Issuer = issuer
		actor.Issuer = issuer
		ack, err := s.apply(ctx, snapshot, now)
		require.NoError(t, err)
		require.NotContains(t, ack.ReadyGrantIDs, g.ID)
		_, err = s.authorize(ctx, s.db, actor, now, false)
		require.ErrorIs(t, err, errForbidden)
	}
	_, _, err := s.LoginEmployee(ctx, s.cfg.GVALocalMobileIssuer, p.Subject, "customer")
	require.ErrorIs(t, err, errForbidden)
}

func TestCustomerMobileSyncCreatesLocalAccount(t *testing.T) {
	service, snapshot, _ := fixture(t)
	ctx := context.Background()
	now := time.Now()
	person := Person{ID: "mobile-customer", Issuer: service.cfg.Issuer, Subject: "mobile-customer-subject",
		Name: "Mobile customer", Kind: "employee", Active: true}
	grant := Grant{ID: "customer-mobile", PersonID: person.ID, Channel: "mobile", Version: 1,
		StartsAt: now.Add(-time.Minute), EndsAt: now.Add(time.Hour), GroupIDs: []int64{1}, Active: true}
	snapshot.Version++
	snapshot.People = append(snapshot.People, person)
	snapshot.Grants = append(snapshot.Grants, grant)

	ack, err := service.apply(ctx, snapshot, now)
	if err != nil || slices.Contains(ack.ReadyGrantIDs, grant.ID) {
		t.Fatalf("mobile grant must wait for native permission: %+v, %v", ack, err)
	}
	var link models.SiteAccessUser
	if err := service.db.First(&link, "person_id = ?", person.ID).Error; err != nil {
		t.Fatalf("mobile sync did not create a local account mapping: %v", err)
	}
	if !link.Generated || link.Issuer != person.Issuer || link.Subject != person.Subject || link.GroupID != 0 {
		t.Fatalf("unexpected mobile account mapping: %+v", link)
	}
	var user models.User
	if err := service.db.First(&user, link.LocalID).Error; err != nil || user.Roles != "" {
		t.Fatalf("new mobile account must start without roles: %v", err)
	}
	if user.Belong != models.ManagedOIDCSource {
		t.Fatalf("wrong identity source for Keycloak customer: %q", user.Belong)
	}
	if err := service.db.Model(&user).Updates(map[string]any{"belong": managedOwner, "roles": "Guest"}).Error; err != nil {
		t.Fatal(err)
	}
	ack, err = service.apply(ctx, snapshot, now.Add(time.Second))
	if err != nil || slices.Contains(ack.ReadyGrantIDs, grant.ID) {
		t.Fatalf("repeated sync changed mobile permissions: %+v, %v", ack, err)
	}
	var repeated models.SiteAccessUser
	if err := service.db.First(&repeated, "person_id = ?", person.ID).Error; err != nil || repeated.LocalID != link.LocalID {
		t.Fatalf("repeated sync did not reuse the account: %+v, %v", repeated, err)
	}
	if err := service.db.First(&user, link.LocalID).Error; err != nil || user.Belong != models.ManagedOIDCSource || user.Roles != "Guest" {
		t.Fatalf("source correction failed or modified local roles: %v", err)
	}
	loggedIn, _, err := service.LoginEmployee(ctx, person.Issuer, person.Subject, "customer")
	require.NoError(t, err)
	require.Equal(t, "Guest", loggedIn.Roles)
	require.Equal(t, user.Username, loggedIn.Username)
	var memberships int64
	require.NoError(t, service.db.Model(&models.UserGroupMember{}).Where("user_id = ?", user.Id).Count(&memberships).Error)
	require.Zero(t, memberships)
	service.cfg.CustomerMobileRole = "customer-reader"
	service.cfg.CustomerMobileTeam = "mobile-readers"
	team := models.UserGroup{Name: service.cfg.CustomerMobileTeam}
	if err := service.db.Create(&team).Error; err != nil {
		t.Fatal(err)
	}
	for _, record := range []any{
		&models.RoleOperation{RoleName: service.cfg.CustomerMobileRole, Operation: opTargets},
		&models.BusiGroupMember{UserGroupId: team.Id, BusiGroupId: 1, PermFlag: "ro"},
		&models.BusiGroupMember{UserGroupId: team.Id, BusiGroupId: 2, PermFlag: "ro"},
	} {
		if err := service.db.Create(record).Error; err != nil {
			t.Fatal(err)
		}
	}
	ack, err = service.apply(ctx, snapshot, now)
	if err != nil || !slices.Contains(ack.ReadyGrantIDs, grant.ID) {
		t.Fatalf("mobile grant not acknowledged: %+v, %v", ack, err)
	}
	actor := Actor{PersonID: person.ID, Issuer: person.Issuer, Subject: person.Subject, GrantID: grant.ID,
		Version: grant.Version, SiteID: snapshot.SiteID, TenantID: snapshot.TenantID, Channel: grant.Channel}
	router := gin.New()
	service.Register(router, nil)
	path := prefix + "/machine/mobile/targets"
	result := serve(t, router, newRequest(t, service, actor, "GET", path, "", ""), http.StatusOK)
	if !bytes.Contains(result, []byte("device1")) || bytes.Contains(result, []byte("device2")) {
		t.Fatalf("unexpected granted devices: %s", result)
	}
	// A local-Web engineer can also have no private group. The customer
	// mobile fallback must never override their local permissions.
	engineer := models.SiteAccessUser{Issuer: person.Issuer, Generated: true, LocalWeb: true}
	auth := service.grantAccess(&user, engineer, grant)
	_, err = auth.groups(ctx, service.db, opTargets, false)
	require.ErrorIs(t, err, errForbidden)
	snapshot.Grants[len(snapshot.Grants)-1].Active = false
	snapshot.Version++
	if _, err := service.apply(ctx, snapshot, now); err != nil {
		t.Fatal(err)
	}
	serve(t, router, newRequest(t, service, actor, "GET", path, "", ""), http.StatusForbidden)
}

func newRequest(t *testing.T, s *Service, a Actor, method, path, body, session string) *http.Request {
	t.Helper()
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
	r.Header.Set("Origin", s.cfg.RemoteOrigin)
	raw, err := json.Marshal(a)
	if err != nil {
		t.Fatal(err)
	}
	encoded := base64.RawURLEncoding.EncodeToString(raw)
	nonce := randomToken()
	timestamp := strconv.FormatInt(time.Now().Unix(), 10)
	text := strings.Join([]string{r.Method, r.URL.EscapedPath(), r.URL.RawQuery, digest(body), encoded, timestamp, nonce}, "\n")
	signer := hmac.New(sha256.New, s.keys[a.Channel])
	_, _ = signer.Write([]byte(text))
	r.Header.Set(actorHeader, encoded)
	r.Header.Set(timeHeader, timestamp)
	r.Header.Set(nonceHeader, nonce)
	r.Header.Set(signatureHeader, base64.RawURLEncoding.EncodeToString(signer.Sum(nil)))
	if session != "" {
		r.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	}
	return r
}

func serve(t *testing.T, r *gin.Engine, req *http.Request, status int) []byte {
	t.Helper()
	rec := httptest.NewRecorder()
	r.ServeHTTP(rec, req)
	if rec.Code != status {
		t.Fatalf("%s %s: HTTP %d, wanted %d: %s", req.Method, req.URL, rec.Code, status, rec.Body.String())
	}
	return rec.Body.Bytes()
}

func TestRemoteSiteScopeAndPreciseRevocation(t *testing.T) {
	s, snapshot, actor := fixture(t)
	r := gin.New()
	assets := http.FS(fstest.MapFS{
		"index.html":                     {Data: []byte(`<html><head><script type="module" src="/assets/site-access-abcd1234.js"></script></head><body><div id="root"></div></body></html>`)},
		"assets/site-access-abcd1234.js": {Data: []byte("export {}")},
	})
	s.Register(r, assets)
	token := randomToken()
	if err := s.cache.Set(context.Background(), sessionKey(s.cfg.SiteID, token), actorBinding(actor), time.Hour).Err(); err != nil {
		t.Fatal(err)
	}
	// The same signed request without the mTLS identity is rejected.
	req := newRequest(t, s, actor, "GET", prefix+"/api/alerts", "", "")
	req.TLS = nil
	serve(t, r, req, http.StatusForbidden)
	serve(t, r, newRequest(t, s, actor, "GET", prefix+"/api/alerts", "", ""), http.StatusUnauthorized)
	serve(t, r, newRequest(t, s, actor, "GET", prefix+"/", "", token), http.StatusSeeOther)
	pageHTML := string(serve(t, r, newRequest(t, s, actor, "GET", "/landing", "", token), http.StatusOK))
	if !strings.Contains(pageHTML, `id="root"`) || !strings.Contains(pageHTML, `name="nightingale-managed-session"`) {
		t.Fatal("managed SSO did not serve the native UI entry")
	}
	s.BindNative(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		identity, ok := ManagedIdentity(req.Context())
		if !ok || identity.UserID == 0 || len(identity.Groups) != 1 || identity.Groups[0] != 1 {
			t.Error("native router did not receive bound web identity")
		}
		w.WriteHeader(http.StatusOK)
	}))
	serve(t, r, newRequest(t, s, actor, "GET", "/api/n9e/self/profile", "", token), http.StatusOK)
	serve(t, r, newRequest(t, s, actor, "GET", "/api/n9e/users", "", token), http.StatusNotFound)
	assetPath := "/assets/site-access-abcd1234.js"
	serve(t, r, newRequest(t, s, actor, "GET", assetPath, "", ""), http.StatusUnauthorized)
	serve(t, r, newRequest(t, s, actor, "GET", assetPath, "", token), http.StatusOK)
	serve(t, r, newRequest(t, s, actor, "GET", "/assets/site-access-abcd1234.js.map", "", token), http.StatusNotFound)

	req = newRequest(t, s, actor, "GET", prefix+"/api/alerts?limit=1", "", token)
	replay := req.Clone(req.Context())
	page := string(serve(t, r, req, http.StatusOK))
	if !strings.Contains(page, `"total":1`) || strings.Contains(page, "secret") || strings.Contains(page, "promQl") {
		t.Fatalf("filter or projection changed: %s", page)
	}
	serve(t, r, replay, http.StatusForbidden)
	serve(t, r, newRequest(t, s, actor, "GET", prefix+"/api/alerts/2", "", token), http.StatusNotFound)
	serve(t, r, newRequest(t, s, actor, "GET", prefix+"/api/targets/3", "", token), http.StatusNotFound)
	body := serve(t, r, newRequest(t, s, actor, "GET", prefix+"/api/targets/1", "", token), http.StatusOK)
	var row targetSummary
	if err := json.Unmarshal(body, &row); err != nil {
		t.Fatal(err)
	}
	note := "authorized"
	writeBody, _ := json.Marshal(noteRequest{Note: &note, Version: row.Version})
	serve(t, r, newRequest(t, s, actor, "PUT", prefix+"/api/targets/1/note", string(writeBody), token), http.StatusOK)
	serve(t, r, newRequest(t, s, actor, "PUT", prefix+"/api/targets/1/note", string(writeBody), token), http.StatusConflict)
	serve(t, r, newRequest(t, s, actor, "PUT", prefix+"/api/targets/2/note", string(writeBody), token), http.StatusNotFound)
	var audit []models.SiteAccessAudit
	if err := s.db.Find(&audit).Error; err != nil || len(audit) != 1 || audit[0].RequestID != "trace-1" {
		t.Fatalf("note audit: %+v %v", audit, err)
	}

	snapshot.Version++
	snapshot.Grants[0].Active = false
	ack, err := s.apply(context.Background(), snapshot, time.Now())
	if err != nil || strings.Join(ack.ReadyGrantIDs, ",") != "grant-2,grant-3" {
		t.Fatalf("unrelated channels lost readiness: %v %+v", err, ack.ReadyGrantIDs)
	}
	serve(t, r, newRequest(t, s, actor, "GET", prefix+"/api/alerts", "", token), http.StatusForbidden)
	serve(t, r, newRequest(t, s, actor, "GET", assetPath, "", token), http.StatusForbidden)
	mobile := actor
	mobile.Channel, mobile.GrantID = "mobile", "grant-2"
	serve(t, r, newRequest(t, s, mobile, "GET", prefix+"/machine/mobile/targets/1", "", ""), http.StatusOK)

	// A healthy site uses the applied authorization snapshot, not forwarded headers.
	healthReq := httptest.NewRequest("GET", prefix+"/health", nil)
	serve(t, r, healthReq, http.StatusForbidden)
	healthReq.TLS = &tls.ConnectionState{VerifiedChains: [][]*x509.Certificate{{{}}}}
	serve(t, r, healthReq, http.StatusNoContent)
	if err := s.db.Model(&models.SiteAccessProjection{}).Where("site_id = ?", s.cfg.SiteID).
		Update("confirmed_at", time.Now().Add(-time.Minute).Unix()).Error; err != nil {
		t.Fatal(err)
	}
	serve(t, r, healthReq, http.StatusServiceUnavailable)
}

func TestMachineChannelAndEmployeeMapping(t *testing.T) {
	s, snapshot, web := fixture(t)
	employee := Person{ID: "employee-1", Issuer: s.cfg.Issuer, Subject: "employee-sub", Name: "张三", Username: "zhangsan", Kind: "employee", Active: true}
	old := models.User{Username: "legacy", Nickname: "Old employee", Roles: managedRole, Password: "old-hash"}
	if err := s.db.Create(&old).Error; err != nil {
		t.Fatal(err)
	}
	legacy := Person{ID: "employee-2", Issuer: s.cfg.Issuer, Subject: "legacy-sub", Name: "Old employee", Kind: "employee", Active: true, LocalUsername: old.Username}
	snapshot.Version++
	snapshot.People = append(snapshot.People, employee, legacy)
	if _, err := s.apply(context.Background(), snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	user, _, err := s.LocalEmployee(context.Background(), employee.Issuer, employee.Subject)
	if err != nil || user.Id == 0 || user.Roles != cconf.EmployeeRole || user.Username != "zhangsan" || user.Nickname != "张三" {
		t.Fatalf("local employee did not start with the read-only preset: %v", err)
	}
	if user.Belong != "OIDC" {
		t.Fatalf("new employee source = %q", user.Belong)
	}
	bound, _, err := s.LocalEmployee(context.Background(), legacy.Issuer, legacy.Subject)
	if err != nil || bound.Id != old.Id || bound.Roles != old.Roles || bound.Belong != old.Belong {
		t.Fatalf("old permissions not preserved: %v", err)
	}
	allowed, readOnly := s.LANAccess(context.Background(), user.Id, true, 0, false)
	if UnmanagedLocal(context.Background(), s.db, user.Id, nil) || !allowed || readOnly {
		t.Fatal("employee alternate authentication was not blocked")
	}
	r := gin.New()
	s.Register(r, nil)
	mobile := web
	mobile.Channel = "mobile"
	mobile.GrantID = "grant-2"
	body := string(serve(t, r, newRequest(t, s, mobile, "GET", prefix+"/machine/mobile/targets/1", "", ""), http.StatusOK))
	if strings.Contains(body, "note") || strings.Contains(body, "prior") {
		t.Fatalf("mobile note leaked: %s", body)
	}
	serve(t, r, newRequest(t, s, web, "GET", prefix+"/machine/mobile/targets/1", "", ""), http.StatusForbidden)

	notify := web
	notify.Channel = "notify"
	notify.GrantID = "grant-3"
	eligible := string(serve(t, r, newRequest(t, s, notify, "POST", prefix+"/machine/notify/eligibility", `{"alertId":1}`, ""), http.StatusOK))
	if !strings.Contains(eligible, `"eligible":true`) {
		t.Fatal(eligible)
	}
	ineligible := string(serve(t, r, newRequest(t, s, notify, "POST", prefix+"/machine/notify/eligibility", `{"alertId":2}`, ""), http.StatusOK))
	if !strings.Contains(ineligible, `"eligible":false`) || strings.Contains(ineligible, "secret") {
		t.Fatal(ineligible)
	}

	snapshot.Version++
	snapshot.People[1].Active = false
	if _, err := s.apply(context.Background(), snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := s.LANAccess(context.Background(), user.Id, true, 0, false); allowed {
		t.Fatal("removed employee can use an existing LAN session")
	}
}

func TestEmployeeOnboardingPreservesLocalChanges(t *testing.T) {
	s, snapshot, _ := fixture(t)
	ctx := context.Background()
	p := Person{ID: "emp-1", Issuer: s.cfg.Issuer, Subject: "emp-1", Username: "zhangsan", Name: "张三", Kind: "employee", Active: true}
	snapshot.People = append(snapshot.People, p)
	sync := func() {
		snapshot.Version++
		if _, err := s.apply(ctx, snapshot, time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	sync()
	var count int64
	if err := s.db.Model(&models.SiteAccessUser{}).Where("person_id=?", p.ID).Count(&count).Error; err != nil || count != 0 {
		t.Fatalf("premature enrollment: %v", err)
	}
	u, _, err := s.LocalEmployee(ctx, p.Issuer, p.Subject)
	if err != nil {
		t.Fatal(err)
	}
	check := func(want int64) {
		t.Helper()
		var groups []int64
		if err := s.db.Model(&models.UserGroupMember{}).Where("user_id=?", u.Id).Pluck("group_id", &groups).Error; err != nil || len(groups) != 1 || groups[0] != want {
			t.Fatalf("team %v, err %v", groups, err)
		}
	}
	check(7)
	verified, grace, err := s.EmployeeSession(ctx, u, 0, false)
	identity, ok := ManagedIdentity(verified)
	if err != nil || grace || !ok || !identity.LocalWeb || !identity.Employee || len(identity.Groups) != 1 || identity.Groups[0] != 1 || len(identity.WriteGroups) != 0 {
		t.Fatalf("invalid employee scope: %+v err=%v", identity, err)
	}
	if _, _, err := s.EmployeeSession(ctx, u, 1, false); err == nil {
		t.Fatal("accepted another session version")
	}
	if err := s.db.Model(&models.User{}).Where("id=?", u.Id).Update("roles", "Custom").Error; err != nil {
		t.Fatal(err)
	}
	if err := s.db.Model(&models.UserGroupMember{}).Where("user_id=?", u.Id).Update("group_id", 1).Error; err != nil {
		t.Fatal(err)
	}
	sync()
	relogin, _, err := s.LocalEmployee(ctx, p.Issuer, p.Subject)
	if err != nil || relogin.Id != u.Id || relogin.Roles != "Custom" {
		t.Fatalf("permissions overwritten: %v", err)
	}
	check(1)
	fresh, err := identity.Refresh(ctx)
	if err != nil || len(fresh.WriteGroups) != 1 || fresh.WriteGroups[0] != 1 {
		t.Fatalf("new scope was not applied: %v", err)
	}
	snapshot.People[len(snapshot.People)-1].Active = false
	sync()
	if identity.Recheck(ctx) == nil {
		t.Fatal("employee retained authorization after revocation")
	}
}
func TestEmployeeOnboardingRejectsSameNameAndProtectedUsers(t *testing.T) {
	s, snapshot, _ := fixture(t)
	ctx := context.Background()
	if err := s.db.Create(&models.User{Username: "existing", Roles: "Standard"}).Error; err != nil {
		t.Fatal(err)
	}
	for i, name := range []string{"EXISTING", "root", "zT_admin", "admin"} {
		p := Person{ID: "staff-" + strconv.Itoa(i), Issuer: s.cfg.Issuer, Subject: name, Username: name, Name: "员工", Kind: "employee", Active: true}
		snapshot.People = append(snapshot.People, p)
		snapshot.Version++
		if _, err := s.apply(ctx, snapshot, time.Now()); err != nil {
			t.Fatal(err)
		}
		if _, _, err := s.LocalEmployee(ctx, p.Issuer, p.Subject); err == nil {
			t.Errorf("accepted employee name %s", name)
		}
	}
}

func TestEmployeePasswordResetRejectsOldSessionAfterResync(t *testing.T) {
	ctx := context.Background()
	s, snapshot, _ := fixture(t)
	employee := Person{ID: "employee-reset", Issuer: s.cfg.Issuer, Subject: "employee-reset-sub", Name: "Employee", Kind: "employee", Active: true}
	snapshot.People = append(snapshot.People, employee)
	snapshot.Version++
	if _, err := s.apply(ctx, snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	user, previousVersion, err := s.LocalEmployee(ctx, employee.Issuer, employee.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if allowed, _ := s.LANAccess(ctx, user.Id, true, previousVersion, false); !allowed {
		t.Fatal("first session was denied")
	}

	snapshot.Version++
	snapshot.People[1].SessionVersion = previousVersion + 1
	if _, err := s.apply(ctx, snapshot, time.Now()); err != nil {
		t.Fatal(err)
	}
	if allowed, _ := s.LANAccess(ctx, user.Id, true, previousVersion, false); allowed {
		t.Fatal("session issued before password reset is still accepted")
	}
	relogin, currentVersion, err := s.LocalEmployee(ctx, employee.Issuer, employee.Subject)
	if err != nil || relogin.Id != user.Id || currentVersion != previousVersion+1 {
		t.Fatalf("fresh login did not retain the local identity and get the new session version: %v", err)
	}
	if allowed, _ := s.LANAccess(ctx, user.Id, true, currentVersion, false); !allowed {
		t.Fatal("session obtained after password reset was denied")
	}
}

func TestIncompleteWebPresetKeepsIndependentChannelsReady(t *testing.T) {
	s, snapshot, _ := fixture(t)
	snapshot.Version++
	snapshot.Grants[0].GroupIDs = []int64{1, 99}
	ack, err := s.apply(context.Background(), snapshot, time.Now())
	if err != nil || strings.Join(ack.ReadyGrantIDs, ",") != "grant-2,grant-3" {
		t.Fatalf("a missing group partially opened the web preset: %+v %v", ack, err)
	}
}

func TestLANReadOnlyGraceUsesOnlyActiveOnlineSessions(t *testing.T) {
	s, snapshot, _ := fixture(t)
	ctx := context.Background()
	now := time.Now()
	employee := Person{ID: "customer-user", Issuer: s.cfg.Issuer, Subject: "customer-sub", Name: "Customer", Kind: "employee", Active: true}
	snapshot.People = append(snapshot.People, employee)
	snapshot.Version++
	if _, err := s.apply(ctx, snapshot, now); err != nil {
		t.Fatal(err)
	}
	user, _, err := s.LocalEmployee(ctx, employee.Issuer, employee.Subject)
	if err != nil {
		t.Fatal(err)
	}
	check := func(managed, safe, wantAllowed, wantReadOnly bool) {
		t.Helper()
		allowed, readOnly := s.LANAccess(ctx, user.Id, managed, 0, safe)
		if allowed != wantAllowed || readOnly != wantReadOnly {
			t.Fatalf("managed=%t safe=%t got (%t,%t), want (%t,%t)", managed, safe, allowed, readOnly, wantAllowed, wantReadOnly)
		}
	}
	backdate := func(age time.Duration) {
		t.Helper()
		if err := s.db.Model(&models.SiteAccessProjection{}).Where("site_id = ?", s.cfg.SiteID).
			Update("confirmed_at", now.Add(-age).Unix()).Error; err != nil {
			t.Fatal(err)
		}
	}
	check(true, false, true, false)
	check(false, true, false, false)
	backdate(time.Minute)
	check(true, true, false, false)
	s.cfg.AllowLANReadonlyGrace = true
	check(true, true, true, true)
	check(true, false, false, false)
	check(false, true, false, false)
	if _, _, err := s.LocalEmployee(ctx, employee.Issuer, employee.Subject); err == nil {
		t.Fatal("a stale projection opened a new managed session")
	}
	backdate(31 * time.Minute)
	check(true, true, false, false)

	snapshot.Version++
	snapshot.People[1].Active = false
	if _, err := s.apply(ctx, snapshot, now); err != nil {
		t.Fatal(err)
	}
	backdate(time.Minute)
	check(true, true, false, false)
}

func TestInvalidLegacyMappingsLeaveOtherRosterAndNativeEmergencyHealthy(t *testing.T) {
	s, snapshot, _ := fixture(t)
	ctx := context.Background()
	s.cfg.LANEmergencyUsers = []string{"sealed-vault"}
	var users []models.User
	for _, user := range []models.User{
		{Username: "facility-chief", Roles: models.AdminRole}, {Username: "root"}, {Username: "sealed-vault"},
		{Username: "person-with-native-roles", Roles: managedRole},
	} {
		if err := s.db.Create(&user).Error; err != nil {
			t.Fatal(err)
		}
		users = append(users, user)
	}
	for i, name := range []string{users[0].Username, users[1].Username, users[2].Username, users[3].Username, users[3].Username, "missing"} {
		tag := strconv.Itoa(i)
		snapshot.People = append(snapshot.People, Person{ID: "employee-" + tag, Issuer: s.cfg.Issuer, Subject: "sub-" + tag,
			Kind: "employee", Active: true, LocalUsername: name})
	}
	// Deliberately preserve an invalid pre-upgrade mapping to verify recovery.
	for _, i := range []int{0, 3} {
		tag := strconv.Itoa(i)
		if err := s.db.Create(&models.SiteAccessUser{PersonID: "employee-" + tag, Issuer: s.cfg.Issuer, Subject: "sub-" + tag, LocalID: users[i].Id}).Error; err != nil {
			t.Fatal(err)
		}
	}
	snapshot.Version++
	ack, err := s.apply(ctx, snapshot, time.Now())
	if err != nil || strings.Join(ack.ReadyGrantIDs, ",") != "grant-1,grant-2,grant-3" ||
		strings.Join(ack.FailedPersonIDs, ",") != "employee-0,employee-1,employee-2,employee-4,employee-5" {
		t.Fatalf("valid engineer grants or mapping status failed to synchronize: %+v %v", ack, err)
	}
	for i, user := range users[:3] {
		if !UnmanagedLocal(ctx, s.db, user.Id, s.cfg.LANEmergencyUsers) {
			t.Fatalf("emergency account %d lost local authentication", i)
		}
		if allowed, _ := s.LANAccess(ctx, user.Id, true, 0, true); allowed {
			t.Fatalf("emergency account %d accepted managed session", i)
		}
	}
	for _, i := range []int{0, 1, 2, 4, 5} {
		if _, _, err := s.LocalEmployee(ctx, s.cfg.Issuer, "sub-"+strconv.Itoa(i)); err == nil {
			t.Fatalf("unavailable local mapping %d was accepted", i)
		}
	}
	person, _, err := s.LocalEmployee(ctx, s.cfg.Issuer, "sub-3")
	if err != nil || person.Id != users[3].Id {
		t.Fatalf("valid existing local employee mapping was not preserved: %v", err)
	}
}

func TestNativeAlertQueueFiltersCandidatesAndKeepsRetry(t *testing.T) {
	s, _, actor := fixture(t)
	s.cfg.AlertPush = true
	var link models.SiteAccessUser
	if err := s.db.First(&link, "person_id = ?", actor.PersonID).Error; err != nil {
		t.Fatal(err)
	}

	received := make(chan alertCandidates, 2)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/site-control/agent/events" || r.Method != http.MethodPost {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		var candidate alertCandidates
		if err := json.NewDecoder(r.Body).Decode(&candidate); err != nil {
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		failed := len(received) == 0
		received <- candidate
		if failed {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer server.Close()
	s.cfg.ControlOrigin, s.client = server.URL, server.Client()
	ids := []int64{link.LocalID, 9999}
	for range 2 {
		if err := s.QueueAlert(context.Background(), 1, 100, ids); err != nil {
			t.Fatal(err)
		}
	}

	now := time.Now()
	if err := s.flushEvents(context.Background(), now); err == nil {
		t.Fatal("failed transfer reported as successful")
	}
	if err := s.flushEvents(context.Background(), now.Add(2*time.Second)); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		dto := <-received
		if len(dto.People) != 1 || dto.People[0] != actor.PersonID || dto.AlertID != 1 || dto.RuleID != 100 {
			t.Fatalf("unexpected alert metadata: %+v", dto)
		}
	}
	var queued int64
	if err := s.db.Model(&models.SiteAccessEvent{}).Count(&queued).Error; err != nil || queued != 0 {
		t.Fatalf("event was not removed after acknowledgment: %v %d", err, queued)
	}
}

func TestSiteLocalApplicationPages(t *testing.T) {
	for _, route := range []string{"/event-pipelines-executions", "/embedded-product/9", "/help/notification-tpls", "/job-task/1/output/12/stdout"} {
		if !localAppPage(route) || pageRoute(route) {
			t.Errorf("missing site-local page %s", route)
		}
	}
	for _, route := range []string{"/help/notification-settings", "/help/sso", "/system", "/users", "/roles", "/user-groups", "/help/notification-tpls/edit", "/api/n9e/users"} {
		if localAppPage(route) {
			t.Errorf("unexpected site-local page %s", route)
		}
	}
}

func TestFirstWebWaitsForVerifiedChannelUsername(t *testing.T) {
	s, snap, actor := unsyncedFixture(t)
	ctx := context.Background()
	require.NoError(t, s.db.Create(&models.Role{Name: cconf.MaintainerRole}).Error)
	for _, op := range []string{opAlerts, opTargets} {
		require.NoError(t, s.db.Create(&models.RoleOperation{RoleName: cconf.MaintainerRole, Operation: op}).Error)
	}
	web := snap.Grants[0]
	snap.Grants = snap.Grants[1:]
	ack, err := s.apply(ctx, snap, time.Now())
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"grant-2", "grant-3"}, ack.ReadyGrantIDs)
	var original models.SiteAccessUser
	require.NoError(t, s.db.First(&original, "person_id = ?", actor.PersonID).Error)

	// An older control plane can send a channel grant before it supplies
	// the account name. Only the two existing read channels are usable.
	web.WebScope, web.GroupIDs = localWebScope, nil
	snap.Grants = append(snap.Grants, web)
	snap.Version++
	ack, err = s.apply(ctx, snap, time.Now())
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"grant-2", "grant-3"}, ack.ReadyGrantIDs)
	_, err = s.authorize(ctx, s.db, actor, time.Now(), false)
	require.ErrorIs(t, err, errForbidden)

	// A collision (including case differences) or invalid name must not
	// claim an existing account or consume the pending Web assignment.
	existing := models.User{Username: "zt_taken", Roles: "Local"}
	require.NoError(t, s.db.Create(&existing).Error)
	for _, invalid := range []string{"taken", "bad name", strings.Repeat("a", 62)} {
		snap.People[0].Username = invalid
		snap.Version++
		ack, err = s.apply(ctx, snap, time.Now())
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"grant-2", "grant-3"}, ack.ReadyGrantIDs)
		_, err = s.authorize(ctx, s.db, actor, time.Now(), false)
		require.ErrorIs(t, err, errForbidden)
	}

	// When the same issuer and subject acquire a verified name, the next
	// sync must finish the existing Web grant without creating a second user.
	snap.People[0].Username = "zhangsan"
	snap.Version++
	ack, err = s.apply(ctx, snap, time.Now())
	require.NoError(t, err)
	require.ElementsMatch(t, []string{"grant-1", "grant-2", "grant-3"}, ack.ReadyGrantIDs)
	auth, err := s.authorize(ctx, s.db, actor, time.Now(), false)
	require.NoError(t, err)
	require.Equal(t, original.LocalID, auth.user.Id)
	require.Equal(t, "ZT_zhangsan", auth.user.Username)
	require.Equal(t, cconf.MaintainerRole, auth.user.Roles)
	require.EqualValues(t, 1, auth.link.DefaultTeamID)
	var owner models.User
	require.NoError(t, s.db.First(&owner, "id = ?", existing.Id).Error)
	require.Equal(t, "zt_taken", owner.Username)
	require.Equal(t, "Local", owner.Roles)
}

func TestFirstLocalWebAfterMachineChannel(t *testing.T) {
	for _, mode := range []string{"mobile", "notify", "disabled", "missing-preset", "role-edited", "team-edited", "legacy-web-first", "old-pending", "old-cleared"} {
		t.Run(mode, func(t *testing.T) {
			s, snap, actor := fixture(t)
			ctx := context.Background()
			require.NoError(t, s.db.Create(&models.Role{Name: cconf.MaintainerRole}).Error)
			for _, op := range []string{opAlerts, opTargets} {
				require.NoError(t, s.db.Create(&models.RoleOperation{RoleName: cconf.MaintainerRole, Operation: op}).Error)
			}
			p := snap.People[0]
			p.ID, p.Subject, p.Username = "next", "next-subject", "newstaff"
			machine, web := snap.Grants[1], snap.Grants[0]
			if mode == "notify" {
				machine = snap.Grants[2]
			}
			machine.ID, machine.PersonID = "next-machine", p.ID
			web.ID, web.PersonID = "next-web", p.ID
			snap.People = append(snap.People, p)
			snap.Grants = append(snap.Grants, machine)
			apply := func() acknowledgment {
				t.Helper()
				snap.Version++
				ack, err := s.apply(ctx, snap, time.Now())
				require.NoError(t, err)
				require.Empty(t, ack.FailedPersonIDs)
				return ack
			}
			require.Contains(t, apply().ReadyGrantIDs, machine.ID)
			var link models.SiteAccessUser
			require.NoError(t, s.db.First(&link, "person_id = ?", p.ID).Error)
			user := func() models.User {
				var u models.User
				require.NoError(t, s.db.First(&u, "id = ?", link.LocalID).Error)
				return u
			}
			inDefault := func() bool {
				var n int64
				require.NoError(t, s.db.Model(&models.UserGroupMember{}).Where("user_id=? AND group_id=1", link.LocalID).Count(&n).Error)
				return n > 0
			}
			require.False(t, inDefault())
			require.Empty(t, user().Roles)
			actor.PersonID, actor.Subject, actor.GrantID = p.ID, p.Subject, web.ID
			_, err := s.authorize(ctx, s.db, actor, time.Now(), false)
			require.ErrorIs(t, err, errForbidden)
			switch mode {
			case "disabled":
				require.NoError(t, s.db.Model(&models.User{}).Where("id=?", link.LocalID).Update("disabled", models.UserDisabled).Error)
			case "missing-preset":
				require.NoError(t, s.db.Where("name = ?", cconf.MaintainerRole).Delete(&models.Role{}).Error)
			case "role-edited":
				require.NoError(t, s.db.Model(&models.User{}).Where("id=?", link.LocalID).Update("roles", "Custom").Error)
			case "team-edited":
				require.NoError(t, s.db.Create(&models.UserGroupMember{GroupId: 7, UserId: link.LocalID}).Error)
			case "old-pending", "old-cleared":
				// Before the upgrade, channel-only users started with a legacy
				// role. An empty role on one of those accounts was a local edit.
				require.NoError(t, s.db.Model(&link).Update("channel_only", false).Error)
				if mode == "old-pending" {
					require.NoError(t, s.db.Model(&models.User{}).Where("id=?", link.LocalID).Update("roles", managedRole).Error)
				} else {
					require.NotContains(t, apply().ReadyGrantIDs, machine.ID)
				}
			case "legacy-web-first":
				snap.Grants = append(snap.Grants, web)
				require.Contains(t, apply().ReadyGrantIDs, web.ID)
				snap.Grants = snap.Grants[:len(snap.Grants)-1]
			}
			web.WebScope, web.GroupIDs = localWebScope, nil
			snap.Grants = append(snap.Grants, web)
			ack := apply()
			if mode == "disabled" {
				require.NotContains(t, ack.ReadyGrantIDs, machine.ID)
				require.NotContains(t, ack.ReadyGrantIDs, web.ID)
				require.Empty(t, user().Roles)
				require.False(t, inDefault())
				require.NoError(t, s.db.Model(&models.User{}).Where("id=?", link.LocalID).Update("disabled", models.UserEnabled).Error)
				ack = apply()
			}
			if mode == "missing-preset" {
				require.Contains(t, ack.ReadyGrantIDs, machine.ID)
				require.NotContains(t, ack.ReadyGrantIDs, web.ID)
				_, err = s.authorize(ctx, s.db, actor, time.Now(), false)
				require.ErrorIs(t, err, errForbidden)
				require.False(t, inDefault())
				require.NoError(t, s.db.Create(&models.Role{Name: cconf.MaintainerRole}).Error)
				ack = apply()
			}
			require.Contains(t, ack.ReadyGrantIDs, web.ID)
			_, err = s.authorize(ctx, s.db, actor, time.Now(), false)
			require.NoError(t, err)
			require.Equal(t, "ZT_newstaff", user().Username)
			if mode == "mobile" || mode == "notify" || mode == "disabled" || mode == "missing-preset" || mode == "old-pending" {
				require.Contains(t, ack.ReadyGrantIDs, machine.ID)
				require.True(t, inDefault())
				require.Equal(t, cconf.MaintainerRole, user().Roles)
				require.NoError(t, s.db.Where("group_id=1 AND user_id=?", link.LocalID).Delete(&models.UserGroupMember{}).Error)
				apply()
				require.False(t, inDefault(), "sync must not restore a membership removed locally")
			} else {
				require.False(t, inDefault())
				if mode == "role-edited" {
					require.Equal(t, "Custom", user().Roles)
				} else if mode == "legacy-web-first" {
					require.Equal(t, managedRole, user().Roles)
				} else {
					require.Empty(t, user().Roles)
				}
			}
		})
	}
}

// EmployeeIngress binds a signed, session-backed test request to the real native router.
func EmployeeIngress(t *testing.T) (*Service, *gorm.DB, func(string, string) *http.Request) {
	t.Helper()
	s, snap, actor := unsyncedFixture(t)
	p := &snap.People[0]
	p.Kind, p.LocalUsername = "employee", "qa-reader"
	snap.Grants = snap.Grants[:1]
	user := models.User{Id: 70, Username: p.LocalUsername, Roles: cconf.EmployeeRole}
	require.NoError(t, s.db.Create(&user).Error)
	require.NoError(t, s.db.Create(&models.UserGroupMember{GroupId: 7, UserId: user.Id}).Error)
	// Both groups are readable locally. Only 1 is in the remote grant.
	require.NoError(t, s.db.Create(&models.BusiGroupMember{BusiGroupId: 2, UserGroupId: 7, PermFlag: "ro"}).Error)
	for _, op := range cconf.EmployeeOperations() {
		require.NoError(t, s.db.Create(&models.RoleOperation{RoleName: cconf.EmployeeRole, Operation: op}).Error)
	}
	ack, err := s.apply(t.Context(), snap, time.Now())
	require.NoError(t, err)
	require.Contains(t, ack.ReadyGrantIDs, actor.GrantID)
	token := randomToken()
	require.NoError(t, s.cache.Set(t.Context(), sessionKey(s.cfg.SiteID, token), actorBinding(actor), time.Hour).Err())
	return s, s.db, func(method, path string) *http.Request {
		return newRequest(t, s, actor, method, "/api/n9e"+path, "", token)
	}
}
