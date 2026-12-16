// Package siteaccess owns the isolated control-plane-managed Nightingale ingress.
package siteaccess

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync/atomic"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/oidcx"
	"github.com/ccfos/nightingale/v6/storage"
	"github.com/toolkits/pkg/logger"
	"github.com/toolkits/pkg/str"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	prefix            = "/site/v17"
	managedRole       = "v17-maintainer"
	managedOwner      = "v17-control"
	staleWindow       = 45 * time.Second
	lanReadonlyWindow = 30 * time.Minute
	opAlerts          = "/alert-cur-events"
	opTargets         = "/targets"
	opNote            = "/targets/put"
	localWebScope     = "site-local"
)

var (
	errForbidden       = errors.New("site access denied")
	errProtectedLocal  = errors.New("local emergency accounts cannot be linked")
	errIdentityMapping = errors.New("site identity mapping is unavailable or conflicting")
)

type Config = cconf.SiteAccessConfig

type Person struct {
	ID             string `json:"id"`
	Issuer         string `json:"issuer"`
	Subject        string `json:"subject"`
	Name           string `json:"name"`
	Username       string `json:"username,omitempty"`
	Kind           string `json:"kind"`
	Active         bool   `json:"active"`
	LocalUsername  string `json:"localUsername,omitempty"`
	SessionVersion uint64 `json:"sessionVersion,omitempty"`
}

type Grant struct {
	ID       string    `json:"id"`
	PersonID string    `json:"personId"`
	Channel  string    `json:"channel"`
	Version  uint64    `json:"version"`
	StartsAt time.Time `json:"startsAt"`
	EndsAt   time.Time `json:"endsAt"`
	GroupIDs []int64   `json:"groupIds"`
	WebScope string    `json:"webScope,omitempty"`
	Active   bool      `json:"active"`
}

func (g Grant) localWeb() bool { return g.Channel == "web" && g.WebScope == localWebScope }

// Apply the same issuer and scope restrictions when acknowledging a grant
// and when serving a request from a previously stored snapshot.
func (g Grant) validFor(person Person, cfg Config) bool {
	if person.Issuer != cfg.Issuer {
		if cfg.GVALocalMobileIssuer == "" || person.Issuer != cfg.GVALocalMobileIssuer || person.Kind != "employee" || g.Channel != "mobile" {
			return false
		}
	}
	if g.localWeb() {
		return person.Kind == "engineer" && len(g.GroupIDs) == 0
	}
	return g.WebScope == "" && len(g.GroupIDs) > 0
}

type Snapshot struct {
	SiteID     string   `json:"siteId"`
	TenantID   string   `json:"tenantId"`
	TenantName string   `json:"tenantName"`
	Version    uint64   `json:"version"`
	People     []Person `json:"people"`
	Grants     []Grant  `json:"grants"`
}

type acknowledgment struct {
	Version                   uint64   `json:"version"`
	GroupIDs                  []int64  `json:"groupIds"`
	Healthy                   bool     `json:"healthy"`
	ReadyGrantIDs             []string `json:"readyGrantIds"`
	FailedPersonIDs           []string `json:"failedPersonIds"`
	EmployeeSessionRevocation bool     `json:"employeeSessionRevocation"`
	LocalWebScope             bool     `json:"localWebScope"`
}

type Service struct {
	ArchiveDataDir string // Same private storage root as Center.Archives.DataDir.

	lastSync   atomic.Int64
	native     atomic.Pointer[http.Handler]
	cfg        Config
	db         *gorm.DB
	cache      storage.Redis
	client     *http.Client
	oidc       *oidcx.SsoClient
	paired     bool
	nativeOIDC func() *oidcx.SsoClient
	keys       map[string][]byte
}

func validOrigin(origin string) bool {
	u, err := url.Parse(origin)
	return err == nil && u.Scheme == "https" && u.Hostname() != "" && u.User == nil &&
		u.Path == "" && u.RawQuery == "" && u.Fragment == ""
}

func isGVALocalMobileIssuer(raw string) bool {
	issuer, err := url.Parse(raw)
	return err == nil && issuer.Scheme == "https" && issuer.Hostname() != "" && issuer.User == nil &&
		issuer.EscapedPath() == "/api/site-wechat/local" && issuer.RawQuery == "" && !issuer.ForceQuery && issuer.Fragment == ""
}

func readKey(path string) ([]byte, error) {
	if path == "" {
		return nil, nil
	}
	content, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	key, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(string(content)))
	if err != nil || len(key) < 32 {
		return nil, errors.New("site access signing key must be base64url and at least 32 bytes")
	}
	return key, nil
}

func New(cfg Config, db *gorm.DB, cache storage.Redis) (*Service, error) {
	if cfg.SiteName == "" {
		cfg.SiteName = cfg.SiteID
	}
	if db == nil || cache == nil || cfg.SiteID == "" || cfg.TenantID == "" ||
		!validOrigin(cfg.ControlOrigin) || !validOrigin(cfg.RemoteOrigin) || cfg.ClientID == "" {
		return nil, errors.New("incomplete site access configuration")
	}
	issuer, err := url.Parse(cfg.Issuer)
	if err != nil || issuer.Scheme != "https" || issuer.Hostname() == "" || issuer.User != nil ||
		issuer.RawQuery != "" || issuer.Fragment != "" || isGVALocalMobileIssuer(cfg.Issuer) ||
		cfg.GVALocalMobileIssuer != "" && !isGVALocalMobileIssuer(cfg.GVALocalMobileIssuer) {
		return nil, errors.New("site access requires a configured HTTPS issuer")
	}
	cert, err := tls.LoadX509KeyPair(cfg.ClientCertFile, cfg.ClientKeyFile)
	if err != nil {
		return nil, fmt.Errorf("load site certificate: %w", err)
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load site trust roots: %w", err)
	}
	if cfg.ControlCAFile != "" {
		pem, err := os.ReadFile(cfg.ControlCAFile)
		if err != nil || !pool.AppendCertsFromPEM(pem) {
			return nil, errors.New("load site control trust roots")
		}
	}
	secret, err := os.ReadFile(cfg.OIDCSecretFile)
	if err != nil || len(strings.TrimSpace(string(secret))) == 0 {
		return nil, errors.New("load site OIDC secret")
	}
	keys := make(map[string][]byte, 3)
	for channel, file := range map[string]string{"web": cfg.GatewayKeyFile, "mobile": cfg.MobileKeyFile, "notify": cfg.NotifyKeyFile} {
		key, err := readKey(file)
		if err != nil || (channel == "web" && len(key) == 0) {
			return nil, fmt.Errorf("invalid site %s signing key", channel)
		}
		for _, previous := range keys {
			if len(key) != 0 && slices.Equal(key, previous) {
				return nil, errors.New("site signing keys must be distinct for each channel")
			}
		}
		keys[channel] = key
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = nil
	transport.TLSClientConfig = &tls.Config{
		MinVersion:   tls.VersionTLS12,
		Certificates: []tls.Certificate{cert},
		RootCAs:      pool,
	}
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}}
	identity, err := oidcx.New(oidcx.Config{
		Enable:         true,
		SsoAddr:        cfg.Issuer,
		BackchannelURL: cfg.OIDCBackchannelURL,
		ClientId:       cfg.ClientID,
		ClientSecret:   strings.TrimSpace(string(secret)),
		RedirectURL:    cfg.RemoteOrigin + prefix + "/callback",
		Scopes:         []string{"openid"},
	})
	if err != nil {
		if identity == nil || !identity.DiscoveryPending() {
			return nil, fmt.Errorf("initialize site OIDC: %w", err)
		}
		logger.Warningf("remote site OIDC discovery pending, will retry during synchronization: %v", err)
	}
	return &Service{cfg: cfg, db: db, cache: cache, client: client, oidc: identity, keys: keys}, nil
}

func (s *Service) Start(ctx context.Context) {
	s.start(ctx, false)
}

func (s *Service) start(ctx context.Context, synced bool) {
	if s.cfg.AlertPush {
		go s.loopEvents(ctx)
	}
	go func() {
		ticker := time.NewTicker(10 * time.Second)
		defer ticker.Stop()
		for {
			if !synced {
				if err := s.sync(ctx); err != nil && ctx.Err() == nil {
					logger.Warningf("site access synchronization failed: %v", err)
				}
			}
			synced = false
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
}

func (s *Service) webDiscoveryPending() bool {
	return s.oidc != nil && s.oidc.DiscoveryPending()
}

func (s *Service) sync(ctx context.Context) error {
	// Keep the mTLS roster and independent channels alive during an IdP
	// outage. The remote Web channel remains unavailable until discovery.
	if s.webDiscoveryPending() {
		if err := s.oidc.RetryDiscovery(); err != nil {
			logger.Warningf("remote site OIDC discovery pending: %v", err)
		}
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, s.cfg.ControlOrigin+"/api/site-control/agent/snapshot", nil)
	if err != nil {
		return err
	}
	resp, err := s.client.Do(request)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("site snapshot HTTP %d", resp.StatusCode)
	}
	var snapshot Snapshot
	if err := json.NewDecoder(http.MaxBytesReader(nil, resp.Body, 8<<20)).Decode(&snapshot); err != nil {
		return errors.New("invalid site snapshot JSON")
	}
	ack, err := s.apply(ctx, snapshot, time.Now())
	if err != nil {
		return err
	}
	if err := s.post(ctx, "/api/site-control/agent/ack", ack); err != nil {
		return err
	}
	s.lastSync.Store(time.Now().Unix())
	return nil
}

func (s *Service) post(ctx context.Context, path string, body any) error {
	payload, err := json.Marshal(body)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.cfg.ControlOrigin+path, strings.NewReader(string(payload)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := s.client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("site POST %s: HTTP %d", path, resp.StatusCode)
	}
	return nil
}

func (s *Service) apply(ctx context.Context, snapshot Snapshot, now time.Time) (acknowledgment, error) {
	if snapshot.SiteID != s.cfg.SiteID || snapshot.TenantID != s.cfg.TenantID {
		return acknowledgment{}, errors.New("site snapshot identity mismatch")
	}
	ack := acknowledgment{Version: snapshot.Version, Healthy: true, EmployeeSessionRevocation: true, LocalWebScope: true, GroupIDs: []int64{}, ReadyGrantIDs: []string{}, FailedPersonIDs: []string{}}
	snapshot.People = slices.Clone(snapshot.People)
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		var prior models.SiteAccessProjection
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&prior, "site_id = ?", snapshot.SiteID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if prior.Version > snapshot.Version {
			return errors.New("refusing older site authorization snapshot")
		}
		if err := tx.Model(&models.BusiGroup{}).Where("id > 0").Order("id").Pluck("id", &ack.GroupIDs).Error; err != nil {
			return err
		}
		groups := make(map[int64]struct{}, len(ack.GroupIDs))
		for _, id := range ack.GroupIDs {
			groups[id] = struct{}{}
		}
		identities := make(map[string]int)
		legacyNames := make(map[string]int)
		people := make(map[string]Person)
		for _, person := range snapshot.People {
			localMobile := s.cfg.GVALocalMobileIssuer != "" && person.Issuer == s.cfg.GVALocalMobileIssuer && person.Kind == "employee"
			if person.ID == "" || person.Subject == "" || person.Issuer != s.cfg.Issuer && !localMobile ||
				person.Kind != "engineer" && person.Kind != "employee" {
				return errors.New("invalid person in site snapshot")
			}
			if _, exists := people[person.ID]; exists {
				return errors.New("duplicate person in site snapshot")
			}
			people[person.ID] = person
			if person.Active {
				identities[person.Issuer+"\x00"+person.Subject]++
				if person.Kind == "employee" && person.LocalUsername != "" {
					legacyNames[strings.ToLower(person.LocalUsername)]++
				}
			}
		}
		activeGrants := make(map[string]map[string]Grant)
		for _, grant := range snapshot.Grants {
			if !grant.Active || !now.Before(grant.EndsAt) {
				continue
			}
			person, exists := people[grant.PersonID]
			if !exists || grant.ID == "" || grant.Version == 0 ||
				(grant.Channel != "web" && grant.Channel != "mobile" && grant.Channel != "notify") {
				return errors.New("invalid active grant in site snapshot")
			}
			if _, configured := s.keys[grant.Channel]; !configured || !grant.validFor(person, s.cfg) {
				continue
			}
			if activeGrants[grant.PersonID] == nil {
				activeGrants[grant.PersonID] = make(map[string]Grant)
			}
			if _, exists := activeGrants[grant.PersonID][grant.Channel]; exists {
				return errors.New("duplicate live channel grant in site snapshot")
			}
			activeGrants[grant.PersonID][grant.Channel] = grant
		}
		reconciled := make(map[int64]bool)
		rejectMapping := func(index int, personID string) {
			snapshot.People[index].Active = false
			ack.FailedPersonIDs = append(ack.FailedPersonIDs, personID)
		}
		for index, person := range snapshot.People {
			if !person.Active {
				continue
			}
			if identities[person.Issuer+"\x00"+person.Subject] > 1 {
				rejectMapping(index, person.ID)
				continue
			}
			if person.Kind == "employee" && legacyNames[strings.ToLower(person.LocalUsername)] > 1 {
				var known int64
				if err := tx.Model(&models.SiteAccessUser{}).Where("person_id = ?", person.ID).Count(&known).Error; err != nil {
					return err
				}
				if known == 0 {
					rejectMapping(index, person.ID)
					continue
				}
			}
			grants := activeGrants[person.ID]
			localWeb := person.Kind == "engineer" && grants["web"].localWeb()
			if person.Kind == "engineer" && len(grants) == 0 {
				continue
			}
			var link models.SiteAccessUser
			if person.Kind == "employee" && person.LocalUsername == "" && grants["web"].ID == "" && grants["mobile"].ID == "" {
				err := tx.First(&link, "person_id = ?", person.ID).Error
				if errors.Is(err, gorm.ErrRecordNotFound) {
					continue
				}
				if err != nil {
					return err
				}
			} else {
				var err error
				link, err = s.ensureUser(tx, person, now, grants)
				if errors.Is(err, errProtectedLocal) || errors.Is(err, errIdentityMapping) {
					rejectMapping(index, person.ID)
					logger.Warningf("skip managed local mapping for person %q: %v", person.ID, err)
					continue
				}
				if err != nil {
					return err
				}
			}
			if link.Issuer != person.Issuer || link.Subject != person.Subject || (person.Kind == "engineer") != link.IsEngineer() {
				rejectMapping(index, person.ID)
				continue
			}
			if link.DefaultTeamID > 0 {
				if err := syncDefaultTeam(tx, &link, localWeb); err != nil {
					return err
				}
			}
			if link.GroupID > 0 {
				desired := make(map[int64]string)
				for channel, grant := range grants {
					if grant.localWeb() {
						continue
					}
					for _, id := range grant.GroupIDs {
						if _, exists := groups[id]; !exists {
							continue
						}
						if channel == "web" {
							desired[id] = "rw"
						} else if desired[id] == "" {
							desired[id] = "ro"
						}
					}
				}
				if err := bindGroups(tx, link.GroupID, desired); err != nil {
					return err
				}
				reconciled[link.GroupID] = true
			}
			user, err := models.UserGetById(nctx.NewContext(ctx, tx, true), link.LocalID)
			if err != nil {
				return err
			}
			if user == nil || user.IsAdmin() || (!link.Generated && protectedLocal(user, s.cfg.LANEmergencyUsers)) {
				rejectMapping(index, person.ID)
				continue
			}
			if link.Generated && link.Issuer == s.cfg.Issuer && (user.Belong == managedOwner || user.Belong == "oidc") {
				if err := tx.Model(&models.User{}).Where("id = ? AND belong = ?", user.Id, user.Belong).
					UpdateColumn("belong", models.ManagedOIDCSource).Error; err != nil {
					return err
				}
			}
			if user.IsDisabled() {
				continue
			}
			for _, grant := range grants {
				if grant.Channel == "web" && s.webDiscoveryPending() {
					continue
				}
				auth := s.grantAccess(user, link, grant)
				ready, err := auth.ready(ctx, tx, groups)
				if err != nil {
					return err
				}
				if ready {
					ack.ReadyGrantIDs = append(ack.ReadyGrantIDs, grant.ID)
				}
			}
		}

		// Only the group's centrally managed bindings are removed. Grants for
		// another channel can keep its authorized scope read-only.
		var managed []models.SiteAccessUser
		if err := tx.Where("group_id > 0").Find(&managed).Error; err != nil {
			return err
		}
		for _, link := range managed {
			if reconciled[link.GroupID] {
				continue
			}
			if err := bindGroups(tx, link.GroupID, nil); err != nil {
				return err
			}
		}
		var defaultMembers []models.SiteAccessUser
		if err := tx.Where("default_team_id > 0 AND default_team_suspended = ?", false).Find(&defaultMembers).Error; err != nil {
			return err
		}
		for _, link := range defaultMembers {
			personActive := slices.ContainsFunc(snapshot.People, func(person Person) bool { return person.ID == link.PersonID && person.Active })
			if personActive && activeGrants[link.PersonID]["web"].localWeb() {
				continue
			}
			if err := syncDefaultTeam(tx, &link, false); err != nil {
				return err
			}
		}
		slices.Sort(ack.ReadyGrantIDs)
		slices.Sort(ack.FailedPersonIDs)
		payload, err := json.Marshal(snapshot)
		if err != nil {
			return err
		}
		state := models.SiteAccessProjection{SiteID: snapshot.SiteID, Version: snapshot.Version, Payload: models.SiteAccessPayload(payload), ConfirmedAt: now.Unix()}
		return tx.Clauses(clause.OnConflict{UpdateAll: true}).Create(&state).Error
	})
	return ack, err
}

func (auth access) ready(ctx context.Context, tx *gorm.DB, known map[int64]struct{}) (bool, error) {
	grant := auth.grant
	if grant.localWeb() {
		return auth.link.LocalWeb, nil
	}
	if grant.Channel == "web" {
		// The grant fixes which business groups may be maintained. Native local
		// roles independently determine the menus and operations for this user.
		local, err := models.MyBusiGroupIds(nctx.NewContext(ctx, tx, true), auth.user.Id)
		if err != nil {
			return false, err
		}
		for _, id := range grant.GroupIDs {
			if _, exists := known[id]; !exists || !slices.Contains(local, id) {
				return false, nil
			}
		}
		if len(grant.GroupIDs) == 0 {
			return false, nil
		}
		return true, nil
	}
	operations := []string{opAlerts}
	if grant.Channel != "notify" {
		operations = append(operations, opTargets)
	}
	for _, operation := range operations {
		groups, err := auth.groups(ctx, tx, operation, false)
		if errors.Is(err, errForbidden) {
			continue
		}
		if err != nil {
			return false, err
		}
		for _, group := range groups {
			if _, found := known[group]; found {
				return true, nil
			}
		}
	}
	return false, nil
}

// Only a legacy Web grant may still require this compatibility role.
func ensureLegacyWebRole(tx *gorm.DB) error {
	var role models.Role
	err := tx.First(&role, "name = ?", managedRole).Error
	if err == nil {
		// Once provisioned, the site administrator owns the native role.
		return nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return err
	}
	role = models.Role{Name: managedRole, Note: "V1.7 GVA-managed remote access"}
	if err := tx.Create(&role).Error; err != nil {
		return err
	}
	for _, op := range []string{opAlerts, opTargets, opNote} {
		entry := models.RoleOperation{RoleName: managedRole, Operation: op}
		if err := tx.Where(&entry).FirstOrCreate(&entry).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) ensureUser(tx *gorm.DB, person Person, now time.Time, grants map[string]Grant) (models.SiteAccessUser, error) {
	web, hasWeb := grants["web"]
	localWeb := person.Kind == "engineer" && web.localWeb()
	needsTeam := len(grants) > 0 && (!localWeb || len(grants) > 1)
	var link models.SiteAccessUser
	err := tx.First(&link, "person_id = ?", person.ID).Error
	if err == nil {
		if link.Issuer != person.Issuer || link.Subject != person.Subject || (person.Kind == "engineer") != link.IsEngineer() {
			return link, errIdentityMapping
		}
		if !link.Generated {
			var user models.User
			if err := tx.First(&user, "id = ?", link.LocalID).Error; err != nil {
				if errors.Is(err, gorm.ErrRecordNotFound) {
					return link, errIdentityMapping
				}
				return link, err
			}
			if person.LocalUsername != "" && user.Username != person.LocalUsername {
				return link, errIdentityMapping
			}
			if protectedLocal(&user, s.cfg.LANEmergencyUsers) {
				return link, errProtectedLocal
			}
		}
		if person.Kind == "engineer" && hasWeb && (link.WebPresetPending || link.ChannelOnly) {
			if err := applyFirstWebPreset(tx, &link, person, localWeb); err != nil {
				if errors.Is(err, errIdentityMapping) {
					// Preserve first-Web eligibility for a later sync. Keep
					// checking the independent channels against their own grants.
					return link, nil
				}
				return link, err
			}
			link.WebPresetPending, link.ChannelOnly = false, false
			if err := tx.Model(&link).Updates(map[string]any{"web_preset_pending": false, "channel_only": false}).Error; err != nil {
				return link, err
			}
		}
		if localWeb && link.Generated && utf8.RuneCountInString(person.Name) <= 64 && !str.Dangerous(person.Name) {
			if err := tx.Model(&models.User{}).Where("id = ? AND nickname <> ?", link.LocalID, person.Name).Update("nickname", person.Name).Error; err != nil {
				return link, err
			}
		}
		if localWeb && !link.LocalWeb {
			// An explicit conversion preserves the account, roles and local teams.
			// The old per-person projection must stop contributing native ACLs.
			if err := tx.Where("group_id = ? AND user_id = ?", link.GroupID, link.LocalID).Delete(&models.UserGroupMember{}).Error; err != nil {
				return link, err
			}
			link.LocalWeb = true
			if err := tx.Model(&link).Update("local_web", true).Error; err != nil {
				return link, err
			}
		}
		if person.Kind == "engineer" && link.GroupID == 0 && needsTeam {
			if err := createPrivateTeam(tx, &link, now); err != nil {
				return link, err
			}
			return link, tx.Model(&link).Update("group_id", link.GroupID).Error
		}
		return link, nil
	}
	if !errors.Is(err, gorm.ErrRecordNotFound) {
		return link, err
	}
	var bound int64
	if err := tx.Model(&models.SiteAccessUser{}).Where("issuer = ? AND subject = ?", person.Issuer, person.Subject).Count(&bound).Error; err != nil {
		return link, err
	}
	if bound > 0 {
		return link, errIdentityMapping
	}
	var user models.User
	if person.Kind == "employee" && person.LocalUsername != "" {
		if err := tx.First(&user, "username = ?", person.LocalUsername).Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return link, errIdentityMapping
			}
			return link, err
		}
		if protectedLocal(&user, s.cfg.LANEmergencyUsers) {
			return link, errProtectedLocal
		}
		if err := tx.Model(&models.SiteAccessUser{}).Where("local_id = ?", user.Id).Count(&bound).Error; err != nil {
			return link, err
		}
		if bound > 0 {
			return link, errIdentityMapping
		}
	} else {
		// A grant can arrive before the first employee login or engineer Web
		// grant. Reserve the identity without assigning native permissions yet.
		link.ChannelOnly = person.Kind == "employee" || !hasWeb
		link.WebPresetPending = person.Kind == "engineer" && !hasWeb && person.Username != ""
		username := legacySiteName(person.ID)
		var teamID int64
		if person.Kind == "employee" {
			username, err = s.employeeUsername(person)
			if err != nil {
				return link, err
			}
		} else if localWeb || link.WebPresetPending {
			username, err = engineerUsername(person)
			if err != nil {
				return link, err
			}
			if localWeb {
				teamID, err = defaultWebTeam(tx)
				if err != nil {
					return link, err
				}
			}
		}
		if err := requireUnusedUsername(tx, username); err != nil {
			return link, err
		}
		user.FullSsoFields(models.ManagedOIDCSource, username, person.Name, "", "", []string{})
		switch {
		case localWeb:
			user.Roles = cconf.MaintainerRole
		case person.Kind == "engineer" && hasWeb:
			if err := ensureLegacyWebRole(tx); err != nil {
				return link, err
			}
			user.Roles = managedRole
		}
		if err := tx.Create(&user).Error; err != nil {
			return link, err
		}
		link.Generated = true
		link.LocalWeb = localWeb
		if localWeb {
			// Only engineering grants suspend/reinstate their tracked membership.
			link.DefaultTeamID = teamID
		}
		if teamID > 0 {
			if err := tx.Create(&models.UserGroupMember{GroupId: teamID, UserId: user.Id}).Error; err != nil {
				return link, err
			}
		}
	}
	link.PersonID, link.LocalID = person.ID, user.Id
	link.Issuer, link.Subject = person.Issuer, person.Subject
	if person.Kind == "engineer" && needsTeam {
		if err := createPrivateTeam(tx, &link, now); err != nil {
			return link, err
		}
	}
	return link, tx.Create(&link).Error
}

func legacySiteName(personID string) string {
	return "v17_" + digest(personID)[:24]
}

func (s *Service) employeeUsername(person Person) (string, error) {
	username := person.Username
	if username == "" {
		username = legacySiteName(person.ID)
	}
	if protectedLocal(&models.User{Username: username}, s.cfg.LANEmergencyUsers) ||
		strings.HasPrefix(strings.ToLower(username), "zt_") || strings.ContainsFunc(username, unicode.IsSpace) ||
		utf8.RuneCountInString(username) > 64 || str.Dangerous(username) ||
		utf8.RuneCountInString(person.Name) > 64 || str.Dangerous(person.Name) {
		return "", errIdentityMapping
	}
	return username, nil
}

func engineerUsername(person Person) (string, error) {
	if person.Username == "" || strings.ContainsAny(person.Username, " \t\r\n") ||
		utf8.RuneCountInString(person.Username) > 61 || str.Dangerous(person.Username) ||
		utf8.RuneCountInString(person.Name) > 64 || str.Dangerous(person.Name) {
		return "", errIdentityMapping
	}
	return "ZT_" + person.Username, nil
}

func requireUnusedUsername(tx *gorm.DB, username string) error {
	var count int64
	if err := tx.Model(&models.User{}).Where("LOWER(username) = ?", strings.ToLower(username)).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		return errIdentityMapping
	}
	return nil
}

// The first local Web preset requires a verified username. Older pending
// accounts started with the legacy role, so clearing it is an explicit opt-out.
func applyFirstWebPreset(tx *gorm.DB, link *models.SiteAccessUser, person Person, localWeb bool) error {
	if !link.Generated || (!localWeb && !link.ChannelOnly) {
		return nil
	}
	var user models.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, "id = ?", link.LocalID).Error; err != nil {
		return err
	}
	initialRole := managedRole
	if link.ChannelOnly {
		initialRole = ""
	}
	if user.IsDisabled() {
		return errIdentityMapping
	}
	// Only an untouched channel-only placeholder can acquire a late directory
	// name. Never rename a historical Web account or adopt an existing user.
	var username string
	if localWeb && !link.WebPresetPending {
		if !link.ChannelOnly || user.Username != legacySiteName(link.PersonID) || user.Belong != models.ManagedOIDCSource {
			return errIdentityMapping
		}
		var err error
		username, err = engineerUsername(person)
		if err != nil {
			return err
		}
		if err := requireUnusedUsername(tx, username); err != nil {
			return err
		}
	}
	if user.Roles != initialRole {
		return nil
	}
	var memberships []int64
	if err := tx.Model(&models.UserGroupMember{}).Where("user_id = ?", link.LocalID).Pluck("group_id", &memberships).Error; err != nil {
		return err
	}
	if len(memberships) != 1 || memberships[0] != link.GroupID {
		return nil
	}
	if !localWeb {
		if err := ensureLegacyWebRole(tx); err != nil {
			return err
		}
		return tx.Model(&user).Update("roles", managedRole).Error
	}
	teamID, err := defaultWebTeam(tx)
	if err != nil {
		return err
	}
	changes := map[string]any{"roles": cconf.MaintainerRole}
	if username != "" {
		changes["username"] = username
	}
	if err := tx.Model(&user).Updates(changes).Error; err != nil {
		return err
	}
	if err := tx.Create(&models.UserGroupMember{GroupId: teamID, UserId: link.LocalID}).Error; err != nil {
		return err
	}
	link.DefaultTeamID = teamID
	return tx.Model(link).Update("default_team_id", teamID).Error
}

func createPrivateTeam(tx *gorm.DB, link *models.SiteAccessUser, now time.Time) error {
	group := models.UserGroup{Name: legacySiteName(link.PersonID), Note: "V1.7 managed site access", CreateAt: now.Unix(), UpdateAt: now.Unix(), CreateBy: managedOwner, UpdateBy: managedOwner}
	if err := tx.Create(&group).Error; err != nil {
		return err
	}
	link.GroupID = group.Id
	if link.LocalWeb {
		return nil
	}
	return tx.Create(&models.UserGroupMember{GroupId: group.Id, UserId: link.LocalID}).Error
}

// Only an untouched, newly provisioned employee can receive the first-login
// preset. Older mappings and local administrator decisions remain authoritative.
func (s *Service) applyFirstEmployeePreset(tx *gorm.DB, link models.SiteAccessUser, person Person) error {
	var user models.User
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&user, "id = ?", link.LocalID).Error; err != nil {
		return err
	}
	if user.IsDisabled() || user.IsAdmin() {
		return errForbidden
	}
	var memberships int64
	if err := tx.Model(&models.UserGroupMember{}).Where("user_id = ?", link.LocalID).Count(&memberships).Error; err != nil {
		return err
	}
	if user.Roles == "" && memberships == 0 && user.Belong == models.ManagedOIDCSource &&
		(user.Username == legacySiteName(person.ID) || user.Username == person.Username) {
		username, err := s.employeeUsername(person)
		if err != nil {
			return err
		}
		if username != user.Username {
			if err := requireUnusedUsername(tx, username); err != nil {
				return err
			}
		}
		teamID, err := employeeTeam(tx)
		if err != nil {
			return err
		}
		if err := tx.Model(&user).Updates(map[string]any{"username": username, "roles": cconf.EmployeeRole}).Error; err != nil {
			return err
		}
		if err := tx.Create(&models.UserGroupMember{GroupId: teamID, UserId: link.LocalID}).Error; err != nil {
			return err
		}
	}
	return tx.Model(&link).Update("channel_only", false).Error
}

func employeeTeam(tx *gorm.DB) (int64, error) {
	// A name match alone could give new employees an unrelated team's rights.
	// Administrators may rename the installed team and adjust its ACL.
	var ids []int64
	err := tx.Table("user_group AS team").Joins("JOIN role AS preset ON preset.name = ?", cconf.EmployeeRole).
		Where("team.create_by = ?", cconf.EmployeeTeamOwner).Limit(2).Pluck("team.id", &ids).Error
	if err != nil {
		return 0, err
	}
	if len(ids) != 1 || ids[0] <= 0 {
		return 0, errIdentityMapping
	}
	return ids[0], nil
}

func defaultWebTeam(tx *gorm.DB) (int64, error) {
	// The installation creates this binding with both seed IDs set to 1.
	// Do not resolve a shared team by an editable or translated name alone.
	var teamID int64
	err := tx.Table("user_group AS team").Select("team.id").
		Joins("JOIN role AS preset ON preset.name = ?", cconf.MaintainerRole).
		Joins("JOIN busi_group_member AS acl ON acl.user_group_id = team.id").
		Joins("JOIN busi_group AS bg ON bg.id = acl.busi_group_id").
		Where("team.id = ? AND bg.id = ? AND acl.perm_flag = ? AND team.create_by <> ?", 1, 1, "rw", managedOwner).
		Scan(&teamID).Error
	if err != nil {
		return 0, err
	}
	if teamID == 0 {
		return 0, errIdentityMapping
	}
	return teamID, nil
}

func syncDefaultTeam(tx *gorm.DB, link *models.SiteAccessUser, active bool) error {
	member := models.UserGroupMember{GroupId: link.DefaultTeamID, UserId: link.LocalID}
	var count int64
	if err := tx.Model(&member).Where(&member).Count(&count).Error; err != nil {
		return err
	}
	switch {
	case link.DefaultTeamSuspended && active:
		if count == 0 {
			team, err := defaultWebTeam(tx)
			if errors.Is(err, errIdentityMapping) {
				// The site's administrator removed the install-time ACL.
				return tx.Model(link).Update("default_team_id", 0).Error
			}
			if err != nil {
				return err
			}
			if team == link.DefaultTeamID {
				if err := tx.Create(&member).Error; err != nil {
					return err
				}
			}
		} else {
			// A site's administrator re-added the member while it was suspended.
			return tx.Model(link).Update("default_team_id", 0).Error
		}
		return tx.Model(link).Update("default_team_suspended", false).Error
	case !link.DefaultTeamSuspended && count == 0:
		return tx.Model(link).Update("default_team_id", 0).Error
	case !link.DefaultTeamSuspended && !active:
		if err := tx.Where(&member).Delete(&models.UserGroupMember{}).Error; err != nil {
			return err
		}
		return tx.Model(link).Update("default_team_suspended", true).Error
	default:
		return nil
	}
}

func bindGroups(tx *gorm.DB, team int64, desired map[int64]string) error {
	if team <= 0 {
		return errors.New("missing managed user group")
	}
	var current []models.BusiGroupMember
	if err := tx.Where("user_group_id = ?", team).Find(&current).Error; err != nil {
		return err
	}
	for _, binding := range current {
		if flag, exists := desired[binding.BusiGroupId]; exists && binding.PermFlag == flag {
			continue
		}
		if err := tx.Where("user_group_id = ? AND busi_group_id = ?", team, binding.BusiGroupId).Delete(&models.BusiGroupMember{}).Error; err != nil {
			return err
		}
	}
	for group, flag := range desired {
		member := models.BusiGroupMember{UserGroupId: team, BusiGroupId: group, PermFlag: flag}
		if err := tx.Where(&member).FirstOrCreate(&member).Error; err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) projection(db *gorm.DB, now time.Time, lock bool) (Snapshot, error) {
	return s.loadProjection(db, now, lock, staleWindow)
}

func (s *Service) loadProjection(db *gorm.DB, now time.Time, lock bool, validFor time.Duration) (Snapshot, error) {
	var row models.SiteAccessProjection
	if lock {
		db = db.Clauses(clause.Locking{Strength: "UPDATE"})
	}
	if err := db.First(&row, "site_id = ?", s.cfg.SiteID).Error; err != nil {
		return Snapshot{}, err
	}
	elapsed := now.Sub(time.Unix(row.ConfirmedAt, 0))
	if elapsed < -time.Second || elapsed >= validFor {
		return Snapshot{}, errors.New("site authorization synchronization is stale")
	}
	var snapshot Snapshot
	err := json.Unmarshal([]byte(row.Payload), &snapshot)
	return snapshot, err
}

// LocalEmployee preserves the entry point for callers with roster-only identity.
func (s *Service) LocalEmployee(ctx context.Context, issuer, subject string) (*models.User, uint64, error) {
	return s.LoginEmployee(ctx, issuer, subject, "")
}

// LoginEmployee uses the verified OIDC name only for older rosters that lack
// a login name. It can never select a pre-existing local identity by name.
func (s *Service) LoginEmployee(ctx context.Context, issuer, subject, login string) (*models.User, uint64, error) {
	if issuer != s.cfg.Issuer {
		return nil, 0, errForbidden
	}
	var user *models.User
	var sessionVersion uint64
	now := time.Now()
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		snapshot, err := s.projection(tx, now, true)
		if err != nil {
			return err
		}
		for _, person := range snapshot.People {
			if person.Issuer != issuer || person.Subject != subject || person.Kind != "employee" || !person.Active {
				continue
			}
			if person.Username == "" {
				person.Username = login
			}
			link, err := s.ensureUser(tx, person, now, nil)
			if err != nil {
				return err
			}
			if link.Generated && link.ChannelOnly {
				if err := s.applyFirstEmployeePreset(tx, link, person); err != nil {
					return err
				}
			}
			user, err = models.UserGetById(nctx.NewContext(ctx, tx, true), link.LocalID)
			if err != nil {
				return err
			}
			if user == nil || user.IsDisabled() || user.IsAdmin() || (!link.Generated && protectedLocal(user, s.cfg.LANEmergencyUsers)) {
				return errForbidden
			}
			sessionVersion = person.SessionVersion
			return nil
		}
		return errForbidden
	})
	return user, sessionVersion, err
}

func digest(input string) string {
	hash := sha256.Sum256([]byte(input))
	return hex.EncodeToString(hash[:])
}

func randomToken() string {
	return base64.RawURLEncoding.EncodeToString(randBytes())
}

func randBytes() []byte {
	var random [32]byte
	_, _ = rand.Read(random[:])
	return random[:]
}

// LANAccess distinguishes online access from the optional read-only grace.
func (s *Service) LANAccess(ctx context.Context, id int64, managedSession bool, sessionVersion uint64, safeRead bool) (allowed, readOnly bool) {
	_, allowed, readOnly = s.lanAccess(ctx, id, managedSession, sessionVersion, safeRead)
	return allowed, readOnly
}

func (s *Service) lanAccess(ctx context.Context, id int64, managedSession bool, sessionVersion uint64, safeRead bool) (*models.SiteAccessUser, bool, bool) {
	db := s.db.WithContext(ctx)
	link, err := managedLocalLink(db, id, s.cfg.LANEmergencyUsers)
	if err != nil {
		return nil, false, false
	}
	if link == nil {
		return nil, !managedSession, false
	}
	if !managedSession || link.IsEngineer() {
		return nil, false, false
	}
	now := time.Now()
	snapshot, err := s.projection(db, now, false)
	readOnly := err != nil
	if readOnly && s.cfg.AllowLANReadonlyGrace && safeRead {
		snapshot, err = s.loadProjection(db, now, false, lanReadonlyWindow)
	}
	if err != nil {
		return nil, false, false
	}
	for _, person := range snapshot.People {
		if person.ID == link.PersonID && person.Issuer == link.Issuer &&
			person.Subject == link.Subject && person.Kind == "employee" && person.Active && person.SessionVersion == sessionVersion {
			return link, true, readOnly
		}
	}
	return nil, false, false
}

func protectedLocal(user *models.User, emergencyUsers []string) bool {
	if user.Id == 1 || strings.EqualFold(user.Username, "root") || strings.EqualFold(user.Username, "admin") ||
		slices.Contains(strings.Fields(user.Roles), models.AdminRole) {
		return true
	}
	for _, name := range emergencyUsers {
		if strings.EqualFold(user.Username, strings.TrimSpace(name)) {
			return true
		}
	}
	return false
}

func managedLocalLink(db *gorm.DB, id int64, emergencyUsers []string) (*models.SiteAccessUser, error) {
	var link models.SiteAccessUser
	err := db.First(&link, "local_id = ?", id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if isGVALocalMobileIssuer(link.Issuer) {
		return nil, nil
	}
	// A conflicting historical mapping must never disable native recovery.
	if !link.IsEngineer() {
		var user models.User
		if err := db.First(&user, "id = ?", id).Error; err != nil {
			return nil, err
		}
		if !link.Generated && protectedLocal(&user, emergencyUsers) {
			return nil, nil
		}
		if link.Generated && slices.Contains(strings.Fields(user.Roles), models.AdminRole) {
			return nil, errProtectedLocal
		}
	}
	return &link, nil
}

// UnmanagedLocal checks whether legacy authentication is allowed for the user.
func UnmanagedLocal(ctx context.Context, db *gorm.DB, id int64, emergencyUsers []string) bool {
	link, err := managedLocalLink(db.WithContext(ctx), id, emergencyUsers)
	return err == nil && link == nil
}

// UnmanagedSubject prevents a disconnected roster identity from registering
// again through native OIDC under a different username.
func UnmanagedSubject(ctx context.Context, db *gorm.DB, issuer, subject string) bool {
	var count int64
	err := db.WithContext(ctx).Model(&models.SiteAccessUser{}).Where("issuer = ? AND subject = ?", issuer, subject).Count(&count).Error
	return err == nil && count == 0
}
