package router

import (
	"net/http"
	"slices"
	"strings"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	dskittypes "github.com/ccfos/nightingale/v6/dskit/types"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ginx"
	"github.com/gin-gonic/gin"
)

// managedSiteRoutes maps native Gin patterns to business operations. Paths
// absent from this inventory, including identity and system APIs, stay closed.
var managedSiteRoutes = func() map[string]string {
	result := make(map[string]string)
	add := func(operation string, method string, paths ...string) {
		for _, path := range paths {
			key := method + " /api/n9e" + path
			if _, exists := result[key]; exists {
				panic("duplicate managed operation: " + key)
			}
			result[key] = operation
		}
	}
	const (
		get  = http.MethodGet
		post = http.MethodPost
		put  = http.MethodPut
		del  = http.MethodDelete
	)
	// An empty operation is only used for session or scoped UI metadata.
	add("", get, "/self/team-options", "/self/notification-recipients", "/site-info", "/install-date", "/versions", "/self/profile", "/self/perms",
		"/site-access/health", "/busi-groups", "/busi-group/:id/perm/:perm", "/timezones", "/notify-channels", "/contact-keys",
		"/collection/features")
	add("/targets", post, "/target/list")
	add("/targets", get, "/agents/categraf/meta", "/target/extra-meta", "/targets/tags", "/targets", "/targets/stats", "/targets/device-detail", "/targets/device-alerts",
		"/targets/device-metrics", "/remote-access/features")
	add("/targets/put", put, "/targets/note", "/targets/bgids")
	add("/targets/put", post, "/targets/tags")
	add("/targets/put", del, "/targets/tags")
	add("/targets/del", del, "/targets")
	add("/remote-access/terminal", post, "/remote-access/terminal/ticket")
	add("/remote-access/terminal", get, "/remote-access/terminal/socket")
	add("/targets/topology", get, "/topology", "/topology/:id", "/topology/:id/versions/:version/preview")
	add("/targets/topology/download", get, "/topology/:id/versions/:version/original")
	add("/targets/topology/manage", post, "/topology", "/topology/:id/versions", "/topology/:id/versions/:version/preview", "/topology/:id/versions/:version/retry")
	add("/targets/topology/manage", put, "/topology/:id")
	add("/targets/topology/del", del, "/topology/:id")

	add("/alert-cur-events", get, "/alert-cur-event/:eid", "/alert-cur-events/list", "/alert-cur-events/stats",
		"/landing/alerts", "/landing/alert-transitions", "/alert-aggr-views", "/alert-cur-events/card",
		"/event-tagkeys", "/event-tagvalues", "/busi-groups/alertings")
	add("/alert-cur-events", post, "/alert-cur-events/list", "/alert-cur-events/card/details")
	add("/alert-aggr-views/put", post, "/alert-aggr-views")
	add("/alert-aggr-views/put", put, "/alert-aggr-views")
	add("/alert-aggr-views/put", del, "/alert-aggr-views")
	add("/alert-cur-events/del", del, "/alert-cur-events")
	// Notification records choose the current or historical grant after resolving the event.
	add("", get, "/event-notify-records/:eid")
	add("/alert-cur-events", post, "/events-message")
	add("/alert-his-events", get, "/alert-his-event/:eid", "/alert-his-events/list")
	add("/alert-his-events/del", del, "/alert-his-events")

	add("/alert-rules", get, "/alert-rules/callbacks", "/busi-groups/alert-rules",
		"/busi-group/:id/alert-rules", "/alert-rule/:arid", "/alert-rule/:arid/pure", "/alert-rule/:arid/eval-records")
	add("/alert-rules/add", post, "/busi-group/:id/alert-rules", "/busi-group/:id/alert-rules/clone", "/busi-groups/alert-rules/clones")
	add("/alert-rules/import", post, "/busi-group/:id/alert-rules/import", "/busi-group/:id/alert-rules/import-prom-rule")
	add("/alert-rules/test", get, "/alert-eval-detail/:id/logs", "/event-detail/:hash/logs")
	add("/notification-rules", get, "/notification-records/used")
	add("/alert-rules/test", post, "/relabel-test", "/busi-group/:id/alert-rule/test-fire", "/busi-group/alert-rules/notify-tryrun", "/busi-group/alert-rules/enable-tryrun")
	add("/alert-rules/put", put, "/busi-group/:id/alert-rule/:arid", "/busi-group/alert-rule/validate", "/busi-group/:id/alert-rules/fields")
	add("/alert-rules/del", del, "/busi-group/:id/alert-rules")
	add("/alert-mutes", get, "/busi-groups/alert-mutes", "/busi-group/:id/alert-mutes", "/busi-group/:id/alert-mute/:amid")
	add("/alert-mutes/test", post, "/alert-mute-tryrun")
	add("/alert-subscribes/test", post, "/alert-subscribe/alert-subscribes-tryrun")
	add("/alert-mutes/add", post, "/busi-group/:id/alert-mutes", "/busi-group/:id/alert-mutes/preview")
	add("/alert-mutes/put", put, "/busi-group/:id/alert-mute/:amid", "/busi-group/:id/alert-mutes/fields")
	add("/alert-mutes/del", del, "/busi-group/:id/alert-mutes")
	add("/alert-subscribes", get, "/busi-groups/alert-subscribes", "/busi-group/:id/alert-subscribes", "/alert-subscribe/:sid")
	add("/alert-subscribes/add", post, "/busi-group/:id/alert-subscribes")
	add("/alert-subscribes/put", put, "/busi-group/:id/alert-subscribes")
	add("/alert-subscribes/del", del, "/busi-group/:id/alert-subscribes")

	add("/recording-rules", get, "/busi-groups/recording-rules", "/busi-group/:id/recording-rules", "/recording-rule/:rrid")
	add("/recording-rules/add", post, "/busi-group/:id/recording-rules")
	add("/recording-rules/put", put, "/recording-rule/:rrid", "/busi-group/:id/recording-rules/fields")
	add("/recording-rules/del", del, "/busi-group/:id/recording-rules")
	add("/dashboards", get, "/share-charts")
	add("/dashboards/share", post, "/share-charts")
	add("/public-dashboards", get, "/busi-groups/public-boards")
	add("/dashboards", get, "/busi-groups/boards", "/busi-group/:id/boards", "/boards", "/board/:bid", "/board/:bid/pure")
	add("/dashboards/add", post, "/busi-group/:id/boards", "/busi-group/:id/board/:bid/clone", "/busi-groups/boards/clones")
	add("/dashboards/put", put, "/board/:bid", "/board/:bid/configs")
	add("/dashboards/del", del, "/boards")
	add("/dashboards", get, "/dashboard-annotations")
	add("/dashboards/put", post, "/dashboard-annotations")
	add("/dashboards/put", put, "/dashboard-annotation/:id")
	add("/dashboards/del", del, "/dashboard-annotation/:id")
	add("/metrics-built-in", get, "/builtin-metrics", "/builtin-metrics/types", "/builtin-metrics/types/default",
		"/builtin-metrics/collectors", "/builtin-metric-filters")
	add("/metrics-built-in", post, "/builtin-metric-promql")
	add("/builtin-metrics/add", post, "/builtin-metrics", "/builtin-metric-filters")
	add("/builtin-metrics/put", put, "/builtin-metrics", "/builtin-metric-filters")
	add("/builtin-metrics/del", del, "/builtin-metrics", "/builtin-metric-filters")
	add("/metric/explorer", get, "/metric-views", "/metrics/desc")
	add("/metric/explorer", post, "/metrics/desc")
	add("/metric-views/put", post, "/metric-views")
	add("/metric-views/put", put, "/metric-views")
	add("/metric-views/put", del, "/metric-views")
	add("/site-data/query", get, "/saved-views")
	add("/saved-views/put", post, "/saved-views", "/saved-view/:id/favorite")
	add("/saved-views/put", put, "/saved-view/:id")
	add("/saved-views/put", del, "/saved-view/:id", "/saved-view/:id/favorite")
	add("/log/index-patterns", get, "/es-index-pattern", "/es-index-pattern-list")
	add("/log/index-patterns/add", post, "/es-index-pattern")
	add("/log/index-patterns/put", put, "/es-index-pattern", "/es-index-patterns/weights")
	add("/log/index-patterns/del", del, "/es-index-pattern")
	add("/site-data/query", get, "/proxy/:id/*url", "/datasource/brief", "/sql-template")
	add("/site-data/query", post, "/proxy/:id/*url", "/datasource/query", "/v2/query-batch", "/query-range-batch",
		"/query-instant-batch", "/ds-query", "/logs-query", "/tdengine-databases", "/tdengine-tables", "/tdengine-columns",
		"/iotdb-databases", "/iotdb-tables", "/iotdb-columns", "/victorialogs-histogram", "/victorialogs-field-names",
		"/victorialogs-field-values", "/loki-label-names", "/loki-label-values", "/loki-parsed-fields",
		"/loki-histogram", "/log-query-batch", "/db-databases", "/db-tables", "/db-desc-table",
		"/indices", "/es-variable", "/fields", "/log-query", "/es-cluster-info", "/os-indices", "/os-variable", "/os-fields")
	add("/datasources", post, "/datasource/list", "/datasource/plugin/list", "/datasource/template-match")
	add("/datasources", get, "/server-clusters")
	add("/datasources/manage", post, "/datasource/upsert", "/datasource/grafana/fetch", "/datasource/grafana/import", "/datasource/desc", "/datasource/status/update")
	add("/datasources/del", del, "/datasource", "/datasource/")
	add("/datasources/purge", del, "/datasource/series")

	add("/job-tpls", get, "/busi-groups/task-tpls", "/busi-group/:id/task-tpls", "/busi-group/:id/task-tpl/:tid")
	add("/job-tpls/add", post, "/busi-group/:id/task-tpls")
	add("/job-tpls/put", put, "/busi-group/:id/task-tpl/:tid")
	add("/job-tpls/put", post, "/busi-group/:id/task-tpls/tags")
	add("/job-tpls/put", del, "/busi-group/:id/task-tpls/tags")
	add("/job-tpls/del", del, "/busi-group/:id/task-tpl/:tid")
	add("/job-tasks/add", post, "/busi-group/:id/tasks")
	add("/job-tasks", get, "/busi-groups/tasks", "/busi-group/:id/tasks")
	// Ibex registers these paths after the native routes. Both path parameters
	// are named "id", so check the task's recorded group before dispatch.
	add("/job-tasks", get, managedTaskPath, managedTaskPath+"/stdout", managedTaskPath+"/stderr",
		managedTaskPath+"/host/:host/stdout", managedTaskPath+"/host/:host/stderr")
	add("/job-tasks/put", put, managedTaskPath+"/action", managedTaskPath+"/host/:host/action")

	add("/notification-rules", get, "/notify-rules", "/notify-rule/:id")
	add("/notification-rules/put", get, "/notify-rule/custom-params")
	add("/notification-rules/add", post, "/notify-rules")
	add("/notification-rules/put", put, "/notify-rule/:id")
	add("/notification-rules/del", del, "/notify-rules")
	add("/notification-channels", get, "/notify-channel-configs", "/simplified-notify-channel-configs", "/notify-channel-config/:id", "/notify-channel-config", "/notify-channel-config/idents")
	add("/notification-channels/add", post, "/notify-channel-configs")
	add("/notification-channels/test", post, "/notify-channel-config/test", "/notify-channel-config/check")
	add("/notification-rules/test", post, "/notify-rule/test", "/notify-rule/event-pipelines-tryrun")
	add("/notification-channels/put", put, "/notify-channel-config/:id")
	add("/notification-channels/del", del, "/notify-channel-configs")
	add("/notification-templates", get, "/message-templates", "/message-template/:id", "/notify-tpls")
	add("/notification-templates/add", post, "/message-templates", "/notify-tpl", "/notify-tpl/preview")
	add("/notification-templates/put", put, "/message-template/:id", "/notify-tpl", "/notify-tpl/content")
	add("/notification-templates/del", del, "/message-templates", "/notify-tpl/:id")
	add("/event-pipelines", get, "/event-pipelines", "/event-pipeline/:id")
	add("/event-pipelines-executions", get, "/event-pipeline-executions",
		"/event-pipeline/:id/executions", "/event-pipeline/:id/execution/:exec_id", "/event-pipeline-execution/:exec_id", "/event-pipeline/:id/execution-stats")
	add("/event-pipelines/add", post, "/event-pipeline")
	add("/event-pipelines/put", put, "/event-pipeline", "/event-pipelines/disabled")
	add("/event-pipelines/del", del, "/event-pipelines")
	add("/event-pipelines/execute", post, "/event-pipeline-tryrun", "/event-processor-tryrun",
		"/event-pipeline/:id/trigger", "/event-pipeline/:id/stream")

	add("/archives", get, "/archives", "/archives/:id", "/archives/:id/versions", "/archives/:id/logs",
		"/archives/licenses", "/archives/limits", "/archives/files/:file_id", "/archives/documents/:document_id",
		"/archives/documents/:document_id/workbook", "/archives/documents/:document_id/versions", "/archives/documents/:document_id/bookmark")
	add("/archives/add", post, "/archives", "/archives/:id/documents")
	add("/archives/finalize", post, "/archives/:id/archive")
	add("/archives/restore", post, "/archives/:id/restore", "/archives/:id/versions/:version_id/restore", "/archives/documents/:document_id/versions/:version_id/restore")
	add("/archives/upload", post, "/archives/:id/files", "/archives/:id/assets")
	add("/archives/put", post, "/archives/documents/:document_id/lease", "/archives/documents/:document_id/lease/resume",
		"/archives/documents/:document_id/draft/discard", "/archives/documents/:document_id/save")
	add("/archives/put", put, "/archives/:id", "/archives/:id/documents/:document_id", "/archives/documents/:document_id/lease",
		"/archives/documents/:document_id/draft", "/archives/documents/:document_id/bookmark")
	add("/archives/put", del, "/archives/documents/:document_id/lease")
	add("/archives/del", del, "/archives", "/archives/:id", "/archives/:id/documents/:document_id")
	add("/archives/download", post, "/archives/:id/downloads")
	add("/archives/print", post, "/archives/:id/print")
	// These endpoints also render inline PDFs. The handler checks the requested
	// format, owner and disposition before creating or serving a file.
	add("/archives", post, "/archives/:id/exports")
	add("/archives", get, "/archives/exports/:export_id", "/archives/exports/:export_id/file")
	add("", get, "/ops/config") // Shared by knowledge and case pages; checked below.
	add("/ops/knowledge", get, "/knowledge-documents", "/knowledge-documents/search", "/knowledge-documents/sections/:id",
		"/knowledge-documents/:id", "/ops/knowledge", "/ops/knowledge/:id", "/ops/knowledge/:id/versions",
		"/ops/versions/:version", "/ops/sources")
	add("/ops/knowledge/export", get, "/ops/sources/:source/file")
	add("/ops/knowledge/retry", post, "/knowledge-documents/:id/retry")
	add("/ops/knowledge/add", post, "/ops/knowledge", "/ops/knowledge-draft")
	add("/ops/knowledge/import", post, "/ops/sources", "/ops/sources/from-archive")
	add("/ops/knowledge/put", put, "/ops/knowledge/:id")
	add("/ops/knowledge/publish", post, "/ops/knowledge/:id/publish")
	add("/ops/knowledge/withdraw", post, "/ops/versions/:version/withdraw")
	add("/ops/cases", get, "/ops/policies", "/ops/cases", "/ops/cases/:id", "/ops/cases/:id/matches",
		"/environment/search", "/environment/context", "/environment/trace", "/environment/timeline")
	add("/ops/cases/add", post, "/ops/cases")
	add("/ops/cases/put", post, "/ops/cases/:id/assign", "/ops/cases/:id/merge", "/ops/cases/:id/knowledge",
		"/ops/cases/:id/plans", "/ops/cases/:id/steps", "/ops/cases/:id/evidence/manual",
		"/ops/cases/:id/actions", "/ops/cases/:id/verify", "/ops/cases/:id/checks/:key", "/ops/cases/:id/close",
		"/ops/cases/:id/feedback", "/environment/objects", "/environment/relations", "/environment/relations/:id")
	add("/ops/cases/put", put, "/ops/cases/:id/context")
	add("/ops/cases/execute", post, "/environment/discover", "/ops/cases/:id/collect", "/ops/cases/:id/collect-logs",
		"/ops/cases/:id/actions/:action/result", "/ops/cases/:id/actions/:action/reconcile",
		"/ops/cases/:id/runs")
	add("/ops/cases/approve", post, "/ops/cases/:id/plans/:plan/decision", "/ops/cases/:id/actions/:action/decision")
	add("/ops/cases/policy", post, "/ops/policies/:group/ack-gap")
	add("/ops/cases/execute", del, "/ops/cases/:id/runs")
	add("/ops/cases/policy", put, "/ops/policies")
	add("/nightingale-ai", get, "/assistant/chat/history")
	add("/nightingale-ai", post, "/assistant/chat/new", "/assistant/chat/rename", "/assistant/message/new",
		"/assistant/message/detail", "/assistant/message/history", "/assistant/message/cancel", "/stream")
	add("/nightingale-ai", del, "/assistant/chat/:chatId")

	add("/collection/read", get, "/collection/collectors", "/collection/collector-options", "/collection/profiles", "/collection/templates",
		"/collection/credentials", "/collection/devices", "/collection/devices/:id", "/collection/devices/:id/metrics",
		"/collection/devices/:id/template-diff", "/collection/probes/:id", "/collection/publications", "/collection/audits")
	add("/collection/write", post, "/collection/credentials", "/collection/devices", "/collection/devices/:id/enable",
		"/collection/devices/:id/disable")
	add("/collection/probe", post, "/collection/probes", "/collection/probes/ssh-host-key")
	add("/collection/write", get, "/collection/credentials/:id/references")
	add("/collection/write", put, "/collection/credentials/:id", "/collection/devices/:id")
	add("/collection/probe", del, "/collection/probes/:id")
	add("/collection/delete", del, "/collection/credentials/:id", "/collection/devices/:id")
	add("/collection/site", post, "/collection/collectors", "/collection/collectors/:id/rotate", "/collection/publications/:id/rollback")
	add("/collection/site", put, "/collection/collectors/:id")
	add("/collection/site", del, "/collection/collectors/:id")
	add("/components", get, "/builtin-payload", "/builtin-components", "/builtin-payloads", "/builtin-payloads/cates", "/integrations/icon/:cate/:name",
		"/collection/catalog", "/collection/catalog/:id", "/collection/icons", "/collection/icons/:id/content")
	add("/saved-views/put", post, "/builtin-cate-favorite")
	add("/saved-views/put", del, "/builtin-cate-favorite/:name")
	add("/components/add", post, "/builtin-components", "/builtin-payloads", "/collection/catalog", "/collection/templates")
	add("/components/put", post, "/collection/icons")
	add("/components/put", put, "/builtin-components", "/builtin-payloads", "/collection/categories", "/collection/categories/:id",
		"/collection/categories/:id/move", "/collection/catalog/:id/category", "/collection/catalog/:id/metadata", "/collection/catalog/:id/draft")
	add("/components/publish", put, "/collection/catalog/:id/publish")
	add("/components/del", del, "/builtin-components", "/builtin-payloads", "/collection/catalog/:id", "/collection/categories/:id")
	add("/embedded-products", get, "/embedded-product", "/embedded-product/:id")
	add("/embedded-product/add", post, "/embedded-product")
	add("/embedded-product/put", put, "/embedded-product/:id", "/embedded-product/:id/hide", "/embedded-products/weights")
	add("/embedded-product/delete", del, "/embedded-product/:id")
	add("/remote-access/connections/write", get, "/remote-access/connection")
	add("/remote-access/connections/write", post, "/remote-access/connection/test", "/remote-access/host-key")
	add("/remote-access/connections/write", put, "/remote-access/connection")
	add("/remote-access/connections/write", del, "/remote-access/connection")
	return result
}()

// Remote Web requests have an authenticated identity before Gin routing.
// Local sessions reach the same check from setAuthUser, after JWT validation.
func (rt *Router) managedSitePolicy() gin.HandlerFunc {
	return func(c *gin.Context) {
		if identity, ok := siteaccess.ManagedIdentity(c.Request.Context()); ok && identity.LocalWeb {
			user, err := models.UserGetById(rt.Ctx, identity.UserID)
			ginx.Dangerous(err)
			if user == nil || user.IsDisabled() {
				ginx.Bomb(http.StatusForbidden, "forbidden")
			}
			rt.authorizeBusiness(c, user)
		}
		c.Next()
	}
}

// Page access does not include the secrets or executable definitions behind it.
// Check the editor's grant again when building a read response.
func (rt *Router) canOperate(c *gin.Context, operation string) bool {
	user, ok := c.Get("user")
	if !ok {
		return false
	}
	allowed, err := user.(*models.User).CheckPerm(rt.Ctx, operation)
	ginx.Dangerous(err)
	return allowed
}

func (rt *Router) requireOperation(user *models.User, operation string) {
	allowed, err := user.CheckPerm(rt.Ctx, operation)
	ginx.Dangerous(err)
	if !allowed {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
}

const checkedOperation = "checkedBusinessOperation"

func (rt *Router) authorizeBusiness(c *gin.Context, user *models.User) {
	identity, managed := siteaccess.ManagedIdentity(c.Request.Context())
	pattern := c.FullPath()
	method := c.Request.Method
	operation, known := managedSiteRoutes[method+" "+pattern]
	if managed {
		if !identity.LocalWeb || user.Id != identity.UserID || user.IsAdmin() || c.Query("__token") != "" {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
		if pattern == "/api/cmdb/*path" {
			operation, known = managedCMDBOperation(method, c.Param("path"))
		}
		if identity.Employee && method == http.MethodPost && pattern == "/api/n9e/auth/logout" {
			known = true
		}
		if !known {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
	}
	if !managed && pattern == "/api/n9e/proxy/:id/*url" && !known && !user.IsAdmin() {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	c.Set("userid", user.Id)
	c.Set("username", user.Username)
	c.Set("user", user)
	if pattern == "/api/n9e/ops/config" && !rt.canOperate(c, "/ops/knowledge") && !rt.canOperate(c, "/ops/cases") {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	// Both pages read feature flags. Device data and catalog entries have
	// separate permissions in managedSiteRoutes.
	if pattern == "/api/n9e/collection/features" && !rt.canOperate(c, "/targets") && !rt.canOperate(c, "/components") {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	if operation != "" {
		rt.requireOperation(user, operation)
		c.Set(checkedOperation, operation)
	}
	if operation == "/site-data/query" && !user.IsAdmin() {
		if pattern == "/api/n9e/proxy/:id/*url" && !IsReadOnlyProxyPath(method, c.Param("url")) {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
		cc, _ := dskittypes.CallContextFromCtx(c.Request.Context())
		cc.EnforceReadOnly = true
		cc.EnforceReadOnlyTransaction = true
		c.Request = c.Request.WithContext(dskittypes.WithCallContext(c.Request.Context(), cc))
	}
	if !managed {
		return
	}
	// Never allow the site's global "all groups" switch to override the
	// current team's explicit membership or its read/write mode.
	if strings.HasPrefix(pattern, "/api/n9e/busi-group/:id/") && !strings.Contains(pattern, "/perm/") {
		groups := identity.Groups
		if method != http.MethodGet {
			groups = identity.WriteGroups
		}
		if !slices.Contains(groups, ginx.UrlParamInt64(c, "id")) {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
	}
	if strings.HasPrefix(pattern, "/api/n9e"+managedTaskPath) {
		rt.checkManagedTask(c)
	}
	if operation != "" && method != http.MethodGet && operation != "/site-data/query" {
		ginx.Dangerous(identity.RecordOperation(c.Request.Context(), rt.Ctx.DB, operation, method, pattern))
	}
}

// Admin remains the fallback for non-delegated actions. Only an operation
// actually checked for the current request can replace that requirement.
func (rt *Router) siteMaintenance() gin.HandlerFunc {
	admin := rt.admin()
	return func(c *gin.Context) {
		// Shared maintenance for native sessions remains administrator-only.
		if identity, ok := siteaccess.ManagedIdentity(c.Request.Context()); ok && identity.LocalWeb && c.GetString(checkedOperation) != "" {
			c.Next()
			return
		}
		admin(c)
	}
}

func managedCMDBOperation(method, path string) (string, bool) {
	switch method {
	case http.MethodGet:
		switch path {
		case "/access", "/devices", "/catalog", "/changes":
			return "/targets/cmdb", true
		case "/rack-alerts":
			return "/targets/racks", true
		case "/export":
			return "/targets/cmdb/export", true
		}
	case http.MethodPost:
		switch path {
		case "/devices":
			return "/targets/cmdb/add", true
		case "/import":
			return "/targets/cmdb/import", true
		case "/purge":
			return "/targets/cmdb/purge", true
		case "/restore":
			return "/targets/cmdb/restore", true
		case "/delete":
			return "/targets/cmdb/del", true
		case "/rooms", "/racks":
			return "/targets/cmdb/put", true
		}
	case http.MethodPut:
		if path == "/rooms" || path == "/racks" || cmdbItemPath(path, "devices") {
			return "/targets/cmdb/put", true
		}
	case http.MethodDelete:
		if cmdbItemPath(path, "rooms") || cmdbItemPath(path, "racks") {
			return "/targets/cmdb/del", true
		}
	}
	return "", false
}

func cmdbItemPath(path, collection string) bool {
	id, ok := strings.CutPrefix(path, "/"+collection+"/")
	return ok && id != "" && !strings.Contains(id, "/")
}

func checkManagedFields(c *gin.Context, fields map[string]interface{}, allowed ...string) {
	if !managedWeb(c) {
		return
	}
	for field := range fields {
		if !slices.Contains(allowed, field) {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
	}
}
