package siteaccess

import (
	"context"
	"errors"
	"io"
	"mime"
	"net/http"
	"path"
	"regexp"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type nativeKey struct{}

type NativeIdentity struct {
	actor       Actor
	UserID      int64
	Username    string
	Groups      []int64
	WriteGroups []int64
	Teams       []int64
	LocalWeb    bool
	Employee    bool
	check       func(context.Context) error
	refresh     func(context.Context) (NativeIdentity, error)
}

func ManagedIdentity(ctx context.Context) (NativeIdentity, bool) {
	identity, ok := ctx.Value(nativeKey{}).(NativeIdentity)
	return identity, ok
}

// Recheck verifies the grant on a managed stream after the initial request.
func (identity NativeIdentity) Recheck(ctx context.Context) error {
	if identity.check == nil {
		return errForbidden
	}
	return identity.check(ctx)
}

func (identity NativeIdentity) Binding() string {
	return digest(actorBinding(identity.actor))
}

func (identity NativeIdentity) Refresh(ctx context.Context) (NativeIdentity, error) {
	if identity.refresh == nil {
		return NativeIdentity{}, errForbidden
	}
	return identity.refresh(ctx)
}

// RecordOperation records the authorization to attempt a managed business
// operation, before invoking its handler. It deliberately excludes bodies,
// queries, credentials and connection tokens.
func (identity NativeIdentity) RecordOperation(ctx context.Context, db *gorm.DB, operation, method, resource string) error {
	actor := identity.actor
	return db.WithContext(ctx).Create(&models.SiteAccessAudit{
		PersonID: actor.PersonID, SiteID: actor.SiteID, RequestID: actor.RequestID,
		LocalUserID: identity.UserID, GrantID: actor.GrantID, GrantVersion: actor.Version,
		Operation: operation, Method: method, Resource: resource, CreatedAt: time.Now().Unix(),
	}).Error
}

func (s *Service) BindNative(handler http.Handler) {
	s.native.Store(&handler)
}

var appPage = regexp.MustCompile(`^/(alert-cur-events(/[1-9][0-9]*)?|alert-rules(/(add|edit)/[1-9][0-9]*)?|targets(/list)?)$`)
var appAsset = regexp.MustCompile(`^/(assets|image|font|js|locales)/[A-Za-z0-9_@./-]+\.(js|mjs|css|woff2|ttf|svg|png|jpe?g|gif|webp|ico|json)$`)
var rulesByGroup = regexp.MustCompile(`^/api/n9e/busi-group/[1-9][0-9]*/alert-rules$`)
var ruleEditorMetadata = regexp.MustCompile(`^/api/n9e/proxy/[1-9][0-9]*/api/v1/(metadata|label/__name__/values)$`)
var eventByID = regexp.MustCompile(`^/api/n9e/alert-cur-event/[1-9][0-9]*$`)
var ruleByID = regexp.MustCompile(`^/api/n9e/alert-rule/[1-9][0-9]*(/pure)?$`)
var ruleEdit = regexp.MustCompile(`^/api/n9e/busi-group/[1-9][0-9]*/alert-rule/[1-9][0-9]*$`)
var groupPerm = regexp.MustCompile(`^/api/n9e/busi-group/[1-9][0-9]*/perm/(ro|rw)$`)
var largeMultipart = regexp.MustCompile(`^/api/n9e/(archives/[^/]+/(files|assets)|topology(/[^/]+/versions(/[^/]+/preview)?)?|ops/sources)$`)
var largeDraft = regexp.MustCompile(`^/api/n9e/archives/documents/[^/]+/draft$`)
var largeCatalog = regexp.MustCompile(`^/api/n9e/collection/catalog/[^/]+/(draft|publish)$`)

func webBodyLimit(r *http.Request) int {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil {
		return 1 << 20
	}
	switch {
	case r.Method == http.MethodPost && mediaType == "multipart/form-data" && largeMultipart.MatchString(r.URL.Path):
		return 64 << 20
	case r.Method == http.MethodPut && mediaType == "application/json" && largeDraft.MatchString(r.URL.Path):
		return 12 << 20
	case r.Method == http.MethodPut && mediaType == "application/json" && largeCatalog.MatchString(r.URL.Path):
		return 8 << 20
	default:
		return 1 << 20
	}
}

func pageRoute(route string) bool {
	switch route {
	case "/", "/landing", "/403", "/out-of-service":
		return true
	default:
		return appPage.MatchString(route)
	}
}

func nativeAPIRoute(method, route string) bool {
	switch method {
	case http.MethodGet:
		switch route {
		case "/api/n9e/site-info", "/api/n9e/install-date", "/api/n9e/self/profile",
			"/api/n9e/self/perms", "/api/n9e/versions", "/api/n9e/datasource/brief",
			"/api/n9e/busi-groups", "/api/n9e/targets", "/api/n9e/targets/stats",
			"/api/n9e/landing/alerts", "/api/n9e/landing/alert-transitions", "/api/n9e/targets/device-metrics",
			"/api/n9e/agents/categraf/meta", "/api/n9e/collection/features",
			"/api/n9e/alert-cur-events/list", "/api/n9e/busi-groups/alert-rules",
			"/api/n9e/alert-rules/callbacks", "/api/n9e/timezones", "/api/n9e/notify-channels", "/api/n9e/user-groups", "/api/n9e/notify-rules":
			return true
		}
		return ruleEditorMetadata.MatchString(route) || eventByID.MatchString(route) || rulesByGroup.MatchString(route) || ruleByID.MatchString(route) || groupPerm.MatchString(route)
	case http.MethodPost:
		return rulesByGroup.MatchString(route) || route == "/api/n9e/datasource/query"
	case http.MethodPut:
		return ruleEdit.MatchString(route) || route == "/api/n9e/busi-group/alert-rule/validate" || route == "/api/n9e/targets/note"
	case http.MethodDelete:
		return rulesByGroup.MatchString(route)
	default:
		return false
	}
}

func NativeOperation(operation string) bool {
	switch operation {
	case "/targets", "/targets/put", "/alert-cur-events", "/alert-rules",
		"/alert-rules/add", "/alert-rules/put", "/alert-rules/del":
		return true
	default:
		return false
	}
}

func (s *Service) nativeApp(assets http.FileSystem) gin.HandlerFunc {
	return func(c *gin.Context) {
		req := c.Request
		route, method := req.URL.Path, req.Method
		page := method == http.MethodGet && pageRoute(route)
		asset := method == http.MethodGet && appAsset.MatchString(route)
		if req.URL.RawPath != "" || path.Clean(route) != route || strings.Contains(route, "\\") {
			c.Status(http.StatusNotFound)
			return
		}
		if (method != http.MethodGet || strings.EqualFold(c.GetHeader("Upgrade"), "websocket")) &&
			c.GetHeader("Origin") != s.cfg.RemoteOrigin {
			c.Status(http.StatusForbidden)
			return
		}
		auth, err := s.requestAccess(c, "web")
		if err != nil {
			report(c, err)
			return
		}
		local := auth.grant.localWeb()
		if local && method == http.MethodGet {
			page = localAppPage(route)
		}
		allowedAPI := nativeAPIRoute(method, route)
		if local {
			// The native Router performs the exact method/path permission check.
			allowedAPI = strings.HasPrefix(route, "/api/n9e/") || strings.HasPrefix(route, "/api/cmdb/")
		}
		if !page && !asset && !allowedAPI {
			c.Status(http.StatusNotFound)
			return
		}
		if page {
			serveNativeIndex(c, assets)
			return
		}
		if asset {
			serveUIFile(c, assets, strings.TrimPrefix(route, "/"), http.StatusNotFound)
			return
		}
		// The device list probes these on mount. Group-scoped Web never
		// exposes the collector installer, writer URLs or collection catalog.
		if !local && (route == "/api/n9e/agents/categraf/meta" || route == "/api/n9e/collection/features") {
			groups, err := auth.groups(req.Context(), s.db, opTargets, false)
			if err != nil {
				report(c, err)
				return
			}
			if len(groups) == 0 {
				c.Status(http.StatusForbidden)
				return
			}
			flags := gin.H{"enabled": false, "catalog_enabled": false}
			if route == "/api/n9e/agents/categraf/meta" {
				flags = gin.H{"bundled": false, "collect": false}
			}
			c.JSON(http.StatusOK, gin.H{"dat": flags, "err": ""})
			return
		}
		handler := s.native.Load()
		if handler == nil {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		identity, err := s.nativeIdentity(req.Context(), auth)
		if err != nil {
			report(c, err)
			return
		}
		ctx, cancel := context.WithDeadline(req.Context(), auth.grant.EndsAt)
		defer cancel()
		if local && req.Method == http.MethodPost && managedStream(route) {
			// Gin and the inner router both write the same response. Only the
			// explicitly streamed operations get a longer write deadline.
			_ = http.NewResponseController(c.Writer).SetWriteDeadline(auth.grant.EndsAt)
			go func() {
				ticker := time.NewTicker(5 * time.Second)
				defer ticker.Stop()
				for {
					select {
					case <-ctx.Done():
						return
					case <-ticker.C:
						current, err := s.authorize(ctx, s.db, auth.actor, time.Now(), false)
						if err != nil {
							cancel()
							return
						}
						operation := "/event-pipelines/execute"
						if route == "/api/n9e/stream" {
							operation = "/nightingale-ai"
						}
						allowed, err := current.user.CheckPerm(nctx.NewContext(ctx, s.db, true), operation)
						if err != nil || !allowed {
							cancel()
							return
						}
					}
				}
			}()
		}
		ctx = context.WithValue(ctx, nativeKey{}, identity)
		(*handler).ServeHTTP(c.Writer, req.WithContext(ctx))
	}
}

func managedStream(route string) bool {
	return route == "/api/n9e/stream" ||
		(strings.HasPrefix(route, "/api/n9e/event-pipeline/") && strings.HasSuffix(route, "/stream"))
}

func (s *Service) nativeIdentity(ctx context.Context, auth access) (NativeIdentity, error) {
	identity := NativeIdentity{actor: auth.actor, UserID: auth.user.Id, Username: auth.user.Username, Groups: auth.grant.GroupIDs, LocalWeb: auth.grant.localWeb(), Employee: !auth.link.IsEngineer()}
	if !identity.LocalWeb {
		return identity, nil
	}
	mctx := nctx.NewContext(ctx, s.db, true)
	var err error
	identity.Teams, err = auth.teams(mctx)
	if err != nil {
		return NativeIdentity{}, err
	}
	if err := identity.loadGroups(mctx); err != nil {
		return NativeIdentity{}, err
	}
	identity.check = func(ctx context.Context) error {
		_, err := s.authorize(ctx, s.db, auth.actor, time.Now(), false)
		return err
	}
	identity.refresh = func(ctx context.Context) (NativeIdentity, error) {
		current, err := s.authorize(ctx, s.db, auth.actor, time.Now(), false)
		if err != nil {
			return NativeIdentity{}, err
		}
		return s.nativeIdentity(ctx, current)
	}
	return identity, nil
}

func (identity *NativeIdentity) loadGroups(mctx *nctx.Context) error {
	var err error
	identity.Groups, err = models.BusiGroupIds(mctx, identity.Teams)
	if err != nil {
		return err
	}
	identity.WriteGroups, err = models.BusiGroupIds(mctx, identity.Teams, "rw")
	if err != nil {
		return err
	}
	return nil
}

// EmployeeSession attaches the same local authorization boundary as an
// engineer's Web request, but only after validating this site's employee
// membership, subject and session version. No Web grant is synthesized.
func (s *Service) EmployeeSession(ctx context.Context, user *models.User, version uint64, allowGrace bool) (context.Context, bool, error) {
	if user == nil || user.IsDisabled() || user.IsAdmin() {
		return ctx, false, errForbidden
	}
	link, allowed, readOnly := s.lanAccess(ctx, user.Id, true, version, allowGrace)
	if !allowed || link == nil {
		return ctx, false, errForbidden
	}
	identity := NativeIdentity{
		actor:  Actor{PersonID: link.PersonID, Issuer: link.Issuer, Subject: link.Subject, SiteID: s.cfg.SiteID, Channel: "employee", Version: version},
		UserID: user.Id, Username: user.Username, LocalWeb: true, Employee: true,
	}
	mctx := nctx.NewContext(ctx, s.db, true)
	var err error
	identity.Teams, err = models.MyGroupIds(mctx, user.Id)
	if err != nil {
		return ctx, false, err
	}
	if err = identity.loadGroups(mctx); err != nil {
		return ctx, false, err
	}
	id := user.Id
	identity.refresh = func(req context.Context) (NativeIdentity, error) {
		current, err := models.UserGetById(nctx.NewContext(req, s.db, true), id)
		if err != nil {
			return NativeIdentity{}, err
		}
		verified, _, err := s.EmployeeSession(req, current, version, false)
		if err != nil {
			return NativeIdentity{}, err
		}
		updated, _ := ManagedIdentity(verified)
		return updated, nil
	}
	identity.check = func(req context.Context) error {
		_, err := identity.refresh(req)
		return err
	}
	return context.WithValue(ctx, nativeKey{}, identity), readOnly, nil
}

func localAppPage(route string) bool {
	if pageRoute(route) || route == "/help/notification-tpls" {
		return true
	}
	root, _, _ := strings.Cut(strings.TrimPrefix(route, "/"), "/")
	switch root {
	case "targets", "archives", "ops", "nightingale-ai", "metric", "object", "log", "trace",
		"metrics-built-in", "recording-rules", "dashboards", "dashboard", "chart", "chart-built-in",
		"alert-rules", "alert-mutes", "alert-subscribes", "alert-his-events",
		"job-tpls", "job-tasks", "job-task", "notification-rules", "notification-channels",
		"notification-templates", "event-pipelines", "event-pipeline-executions", "event-pipelines-executions",
		"datasources", "components", "embedded-products", "embedded-product", "collection":
		return true
	default:
		return false
	}
}

func serveNativeIndex(c *gin.Context, assets http.FileSystem) {
	if assets == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	file, err := assets.Open("/index.html")
	if err != nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	defer file.Close()
	page, err := io.ReadAll(io.LimitReader(file, 1<<20))
	if err != nil || !strings.Contains(string(page), "</head>") {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	content := strings.Replace(string(page), "</head>", `<meta name="nightingale-managed-session" content="1"></head>`, 1)
	c.Header("Cache-Control", "no-store")
	c.Header("Referrer-Policy", "no-referrer")
	c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(content))
}

func (s *Service) nativeEntry(c *gin.Context) {
	_, err := s.requestAccess(c, "web")
	if errors.Is(err, errLogin) {
		c.Redirect(http.StatusSeeOther, prefix+"/login")
		return
	}
	if err != nil {
		report(c, err)
		return
	}
	c.Redirect(http.StatusSeeOther, "/landing")
}

// UpdateNativeNotes keeps the site audit and group revalidation for the existing
// Nightingale target-note form.
func (s *Service) UpdateNativeNotes(ctx context.Context, idents []string, note string) error {
	identity, ok := ManagedIdentity(ctx)
	if !ok {
		return errForbidden
	}
	if len(note) > 1024 {
		return errInput
	}
	return s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		auth, err := s.authorize(ctx, tx, identity.actor, time.Now(), true)
		if err != nil {
			return err
		}
		groups, err := auth.groups(ctx, tx, opNote, true)
		if err != nil {
			return err
		}
		for _, ident := range idents {
			var row targetRow
			err := targets(tx, groups).Clauses(clause.Locking{Strength: "UPDATE"}).
				Select("id, ident, note, update_at").Where("ident = ?", ident).Take(&row).Error
			if err != nil {
				return err
			}
			input := noteRequest{Note: &note, Version: row.summary("web").Version}
			if _, err := applyTargetNote(tx, identity.actor, row.ID, input, groups); err != nil {
				return err
			}
		}
		return nil
	})
}
