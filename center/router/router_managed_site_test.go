package router

import (
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestMaintainerCatalogCoversManagedSiteRoutes(t *testing.T) {
	operations, err := cconf.MaintainerOperations()
	if err != nil {
		t.Fatal(err)
	}
	for route, operation := range managedSiteRoutes {
		if operation == "" {
			continue
		}
		if _, ok := operations[operation]; !ok {
			t.Errorf("%s requires %q, which is missing from the maintenance preset", route, operation)
		}
	}

	for _, route := range []string{
		"GET /api/n9e/users", "PUT /api/n9e/user/:id/profile",
		"PUT /api/n9e/user-group/:id", "POST /api/n9e/busi-group/:id/members",
		"PUT /api/n9e/role/:id/ops", "PUT /api/n9e/config", "PUT /api/n9e/sso-config",
		"POST /api/n9e/source-token", "POST /api/n9e/self/token",
	} {
		if _, ok := managedSiteRoutes[route]; ok {
			t.Errorf("administrative route %s is in the managed catalog", route)
		}
	}
	if _, ok := managedCMDBOperation(http.MethodPut, "/acl"); ok {
		t.Fatal("managed CMDB must keep its authorization editor private")
	}
}

func TestEmployeeRoleAndBusinessRoutes(t *testing.T) {
	ops, err := cconf.MaintainerOperations()
	if err != nil {
		t.Fatal(err)
	}
	read := cconf.EmployeeOperations()
	for _, op := range read {
		if _, ok := ops[op]; !ok {
			t.Errorf("employee operation %q missing from business catalog", op)
		}
	}
	for route, want := range map[string]string{
		"GET /api/n9e/agents/categraf/meta":                         "/targets",
		"GET /api/n9e/busi-group/:id/task/:id":                      "/job-tasks",
		"GET /api/n9e/busi-group/:id/task/:id/host/:host/stdout":    "/job-tasks",
		"PUT /api/n9e/busi-group/:id/task/:id/action":               "/job-tasks/put",
		"PUT /api/n9e/busi-group/:id/task/:id/host/:host/action":    "/job-tasks/put",
		"POST /api/n9e/busi-group/:id/tasks":                        "/job-tasks/add",
		"GET /api/n9e/alert-rule/:arid/eval-records":                "/alert-rules",
		"POST /api/n9e/busi-group/:id/alert-rules/import":           "/alert-rules/import",
		"POST /api/n9e/busi-group/:id/alert-rules/import-prom-rule": "/alert-rules/import",
		"POST /api/n9e/alert-mute-tryrun":                           "/alert-mutes/test",
		"POST /api/n9e/alert-subscribe/alert-subscribes-tryrun":     "/alert-subscribes/test",
		"GET /api/n9e/notify-channel-config/idents":                 "/notification-channels",
		"GET /api/n9e/archives":                                     "/archives",
		"POST /api/n9e/archives/:id/files":                          "/archives/upload",
		"POST /api/n9e/archives/:id/downloads":                      "/archives/download",
		"POST /api/n9e/archives/:id/restore":                        "/archives/restore",
		"POST /api/n9e/archives/:id/archive":                        "/archives/finalize",
		"POST /api/n9e/archives/:id/print":                          "/archives/print",
		"POST /api/n9e/ops/knowledge":                               "/ops/knowledge/add",
		"POST /api/n9e/ops/sources":                                 "/ops/knowledge/import",
		"GET /api/n9e/ops/sources/:source/file":                     "/ops/knowledge/export",
		"POST /api/n9e/ops/cases/:id/collect":                       "/ops/cases/execute",
		"GET /api/n9e/topology/:id/versions/:version/original":      "/targets/topology/download",
		"POST /api/n9e/metric-views":                                "/metric-views/put",
		"PUT /api/n9e/saved-view/:id":                               "/saved-views/put",
		"POST /api/n9e/share-charts":                                "/dashboards/share",
		"PUT /api/n9e/alert-aggr-views":                             "/alert-aggr-views/put",
		"POST /api/n9e/notify-rule/test":                            "/notification-rules/test",
		"POST /api/n9e/notify-channel-config/test":                  "/notification-channels/test",
		"GET /api/n9e/event-pipeline-executions":                    "/event-pipelines-executions",
	} {
		if got := managedSiteRoutes[route]; got != want {
			t.Errorf("%s got %s want %s", route, got, want)
		}
	}
	// A read operation may require POST for a query, a personal AI conversation
	// or PDF rendering. A new non-GET route must be reviewed before employees
	// can reach it, even if someone reuses a view permission for the handler.
	readPosts := map[string][]string{
		"/alert-cur-events": {
			"/alert-cur-events/card/details", "/alert-cur-events/list", "/events-message",
		},
		"/archives": {
			"/archives/:id/exports",
		},
		"/datasources": {
			"/datasource/list", "/datasource/plugin/list", "/datasource/template-match",
		},
		"/metric/explorer": {
			"/metrics/desc",
		},
		"/metrics-built-in": {
			"/builtin-metric-promql",
		},
		"/nightingale-ai": {
			"/assistant/chat/new", "/assistant/chat/rename", "/assistant/message/cancel",
			"/assistant/message/detail", "/assistant/message/history", "/assistant/message/new",
			"/stream",
		},
		"/site-data/query": {
			"/datasource/query", "/db-databases", "/db-desc-table",
			"/db-tables", "/ds-query", "/es-cluster-info",
			"/es-variable", "/fields", "/indices",
			"/iotdb-columns", "/iotdb-databases", "/iotdb-tables",
			"/log-query", "/log-query-batch", "/logs-query",
			"/loki-histogram", "/loki-label-names", "/loki-label-values",
			"/loki-parsed-fields", "/os-fields", "/os-indices",
			"/os-variable", "/proxy/:id/*url", "/query-instant-batch",
			"/query-range-batch", "/tdengine-columns", "/tdengine-databases",
			"/tdengine-tables", "/v2/query-batch", "/victorialogs-field-names",
			"/victorialogs-field-values", "/victorialogs-histogram",
		},
		"/targets": {
			"/target/list",
		},
	}
	for route, op := range managedSiteRoutes {
		if (op != "" && !slices.Contains(read, op)) || strings.HasPrefix(route, "GET ") {
			continue
		}
		if op == "/nightingale-ai" && route == "DELETE /api/n9e/assistant/chat/:chatId" {
			continue
		}
		path, ok := strings.CutPrefix(route, "POST /api/n9e")
		if !ok || !slices.Contains(readPosts[op], path) {
			t.Errorf("unreviewed employee mutation: %s (%s)", route, op)
		}
	}
}

func TestBusinessRoleSaveRejectsAdministrationAndUnknownOperations(t *testing.T) {
	r, rt, u := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.Role{}))
	require.NoError(t, db.Create(&models.Role{Id: 9, Name: cconf.EmployeeRole}).Error)
	require.NoError(t, db.Model(u).Update("roles", "Admin").Error)
	rt.Operations.Ops = []cconf.Ops{{Name: "Archives", Ops: []cconf.SingleOp{{Name: "/archives"}, {Name: "/archives/add"}}}, {Name: "Organization", Ops: []cconf.SingleOp{{Name: "/roles"}}}}
	r.PUT("/api/n9e/role/:id/ops", rt.auth(), rt.user(), rt.perm("/roles/put"), rt.roleBindOperation)
	save := func(ops []string) int { return archiveRequest(r, "PUT", "/api/n9e/role/9/ops", ops, u.Username).Code }
	require.Equal(t, 200, save([]string{"/archives", "/archives/add"}))
	for _, op := range []string{"/roles", "/made-up", "/users/add", "/system/site-settings"} {
		require.GreaterOrEqual(t, save([]string{op}), 400)
		got, err := models.OperationsOfRole(rt.Ctx, []string{cconf.EmployeeRole})
		require.NoError(t, err)
		require.ElementsMatch(t, []string{"/archives", "/archives/add"}, got)
	}
	require.Equal(t, 200, save([]string{}))
	got, err := models.OperationsOfRole(rt.Ctx, []string{cconf.EmployeeRole})
	require.NoError(t, err)
	require.Empty(t, got)
}

func TestRoleAndIdentityAreIndependent(t *testing.T) {
	_, rt, _ := archiveTestRouter(t)
	require.NoError(t, rt.Ctx.DB.AutoMigrate(&models.SiteAccessUser{}))
	require.NoError(t, rt.Ctx.DB.Create(&[]models.SiteAccessUser{{LocalID: 2, PersonID: "tech", LocalWeb: true}, {LocalID: 3, PersonID: "staff"}, {LocalID: 4, PersonID: "legacy", GroupID: 10}}).Error)
	users := []models.User{{Id: 1, Username: "root", Admin: true}, {Id: 2, Username: "old", Roles: "Reader"}, {Id: 3, Username: "ZT_custom", Roles: cconf.MaintainerRole}, {Id: 4}, {Id: 5, Username: "ZT_not_linked", Belong: "oidc", Roles: cconf.EmployeeRole}}
	require.NoError(t, rt.fillPersonTypes(users))
	for i, want := range []string{"local_admin", "engineer", "employee", "engineer", ""} {
		require.Equal(t, want, users[i].PersonType)
	}
}

// A LAN employee's identity is only available after auth(). A shared view
// must not read a resource before authenticating the request on managed sites.
func TestManagedSharedViewsAuthenticateBeforeLookup(t *testing.T) {
	_, rt, _ := archiveTestRouter(t)
	rt.HTTP.ProxyAuth.Enable = false
	rt.Center.SiteAccess.Enable = true
	r := gin.New()
	rt.Config(r)
	for _, path := range []string{
		"/board/1", "/board/1/pure", "/dashboard-annotations?dashboard_id=1&from=1&to=2",
		"/datasource/brief?__token=legacy", "/share-charts?ids=1", "/event-notify-records/1", "/alert-cur-event/1", "/alert-his-event/1",
	} {
		w := archiveRequest(r, http.MethodGet, "/api/n9e"+path, nil, "")
		require.Equal(t, http.StatusUnauthorized, w.Code, path)
	}
}

// Role changes must be applied to an existing authenticated session. An
// empty role cannot use the old public endpoints to bypass a missing grant.
func TestManagedSharedViewsCheckLiveRole(t *testing.T) {
	_, rt, user := archiveTestRouter(t)
	rt.Center.SiteAccess.Enable = true
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.SiteAccessUser{}, &models.Board{}))
	require.NoError(t, db.Create(&models.Board{Id: 1, GroupId: 1, Name: "preview"}).Error)
	r := gin.New()
	rt.Config(r)
	get := func() int { return archiveRequest(r, http.MethodGet, "/api/n9e/board/1/pure", nil, user.Username).Code }
	require.Equal(t, http.StatusForbidden, get())
	require.NoError(t, models.RoleOperationBind(rt.Ctx, user.Roles, []string{"/dashboards"}))
	require.Equal(t, http.StatusOK, get())
	require.NoError(t, models.RoleOperationBind(rt.Ctx, user.Roles, nil))
	require.Equal(t, http.StatusForbidden, get())
}

func TestSubscriptionBatchValidatesEveryGroupBeforeMutation(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	require.NoError(t, rt.Ctx.DB.AutoMigrate(&models.AlertSubscribe{}))
	require.NoError(t, rt.Ctx.DB.Create(&[]models.AlertSubscribe{{Id: 1, GroupId: 1, Name: "allowed"}, {Id: 2, GroupId: 2, Name: "other"}}).Error)
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/alert-subscribes/put", "/alert-subscribes/del"}))
	const path = "/api/n9e/busi-group/:id/alert-subscribes"
	r.PUT(path, rt.auth(), rt.user(), rt.alertSubscribePut)
	r.DELETE(path, rt.auth(), rt.user(), rt.alertSubscribeDel)
	const url = "/api/n9e/busi-group/1/alert-subscribes"
	update := []map[string]any{{"id": 1, "name": "changed"}, {"id": 2, "name": "changed"}}
	require.Equal(t, 403, archiveRequest(r, "PUT", url, update, me.Username).Code)
	require.Equal(t, 403, archiveRequest(r, "DELETE", url, map[string]any{"ids": []int{1, 2}}, me.Username).Code)
	var count int64
	require.NoError(t, rt.Ctx.DB.Model(&models.AlertSubscribe{}).Where("name IN ?", []string{"allowed", "other"}).Count(&count).Error)
	require.EqualValues(t, 2, count)
	require.Equal(t, 200, archiveRequest(r, "DELETE", url, map[string]any{"ids": []int{1}}, me.Username).Code)
	require.NoError(t, rt.Ctx.DB.Model(&models.AlertSubscribe{}).Count(&count).Error)
	require.EqualValues(t, 1, count)
}
