package router

import (
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	imodels "github.com/flashcatcloud/ibex/src/models"
	"github.com/gin-gonic/gin"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
)

func TestNotificationViewingDoesNotRevealRequestConfiguration(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.NotifyChannelConfig{}, &models.NotifyRule{}, &models.UserGroup{}, &models.UserGroupMember{}))
	require.NoError(t, db.Create(&models.UserGroupMember{UserId: me.Id, GroupId: 1}).Error)
	require.NoError(t, db.Create(&models.NotifyChannelConfig{ID: 1, Name: "test-channel", Ident: "test", RequestConfig: &models.RequestConfig{SMTPRequestConfig: &models.SMTPRequestConfig{Password: "private-example"}}}).Error)
	require.NoError(t, db.Create(&models.NotifyRule{ID: 1, Name: "test-rule", UserGroupIds: []int64{1}, NotifyConfigs: []models.NotifyConfig{{ChannelID: 1, Params: map[string]interface{}{"token": "private-example"}}}, ExtraConfig: "private-example"}).Error)
	r.GET("/api/n9e/notify-channel-configs", rt.auth(), rt.user(), rt.notifyChannelsGet)
	r.GET("/api/n9e/notify-channel-config/:id", rt.auth(), rt.user(), rt.notifyChannelGet)
	r.GET("/api/n9e/notify-rules", rt.auth(), rt.user(), rt.notifyRulesGet)
	r.GET("/api/n9e/notify-rule/:id", rt.auth(), rt.user(), rt.notifyRuleGet)
	r.GET("/api/n9e/notify-rule/custom-params", rt.auth(), rt.user(), rt.notifyRuleCustomParamsGet)
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, cconf.EmployeeOperations()))
	for _, route := range []string{"notify-channel-configs", "notify-channel-config/1", "notify-rules", "notify-rule/1"} {
		w := archiveRequest(r, "GET", "/api/n9e/"+route, nil, me.Username)
		require.Equal(t, 200, w.Code, route)
		require.Contains(t, w.Body.String(), "test-", route)
		require.NotContains(t, w.Body.String(), "private-example", route)
	}
	require.Equal(t, 403, archiveRequest(r, "GET", "/api/n9e/notify-rule/custom-params?notify_channel_id=1", nil, me.Username).Code)
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/notification-channels", "/notification-channels/put", "/notification-rules", "/notification-rules/put"}))
	for _, route := range []string{"notify-channel-config/1", "notify-rule/1"} {
		w := archiveRequest(r, "GET", "/api/n9e/"+route, nil, me.Username)
		require.Equal(t, 200, w.Code)
		require.Contains(t, w.Body.String(), "private-example")
	}
}

func TestTeamAndRecipientOptionsNeverReturnAdministrativeData(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.UserGroup{}, &models.UserGroupMember{}))
	require.NoError(t, db.Create(&[]models.UserGroup{{Id: 1, Name: "my-team", Note: "sensitive-note"}, {Id: 2, Name: "other-team"}}).Error)
	require.NoError(t, db.Create(&[]models.User{{Id: 2, Username: "colleague", Email: "private-email"}, {Id: 3, Username: "unrelated"}}).Error)
	require.NoError(t, db.Create(&[]models.UserGroupMember{{UserId: me.Id, GroupId: 1}, {UserId: 2, GroupId: 1}, {UserId: 3, GroupId: 2}}).Error)
	r.GET("/api/n9e/self/team-options", rt.auth(), rt.user(), rt.teamOptions)
	r.GET("/api/n9e/self/notification-recipients", rt.auth(), rt.user(), rt.notificationRecipients)
	w := archiveRequest(r, "GET", "/api/n9e/self/team-options", nil, me.Username)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "my-team")
	require.NotContains(t, w.Body.String(), "other-team")
	require.NotContains(t, w.Body.String(), "sensitive-note")
	const path = "/api/n9e/self/notification-recipients"
	require.Equal(t, 403, archiveRequest(r, "GET", path, nil, me.Username).Code)
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/notification-rules/add"}))
	w = archiveRequest(r, "GET", path, nil, me.Username)
	require.Equal(t, 200, w.Code)
	require.Contains(t, w.Body.String(), "colleague")
	require.NotContains(t, w.Body.String(), "unrelated")
	require.NotContains(t, w.Body.String(), "private-email")
}

func TestBulkBusinessMutationsRejectMixedGroupsBeforeFirstChange(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.AlertMute{}, &models.RecordingRule{}, &models.TaskTpl{}, &models.AlertRule{}))
	for _, id := range []int64{1, 2} {
		for _, row := range []any{&models.AlertMute{Id: id, GroupId: id, Note: "unchanged", DatasourceIds: "[]", PeriodicMutes: "[]"}, &models.RecordingRule{Id: id, GroupId: id, Name: "record", Note: "unchanged"}, &models.TaskTpl{Id: id, GroupId: id, Tags: "initial"}, &models.AlertRule{Id: id, GroupId: id, Name: "rule", Note: "unchanged"}} {
			require.NoError(t, db.Create(row).Error)
		}
	}
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/alert-rules/put", "/alert-mutes/put", "/alert-mutes/del", "/recording-rules/put", "/recording-rules/del", "/job-tpls/put"}))
	g := r.Group("/api/n9e/busi-group/:id", rt.auth(), rt.user())
	g.PUT("/recording-rules/fields", rt.recordingRulePutFields)
	g.PUT("/alert-mutes/fields", rt.alertMutePutFields)
	g.PUT("/alert-rules/fields", rt.alertRulePutFields)
	g.DELETE("/alert-mutes", rt.alertMuteDel)
	g.DELETE("/recording-rules", rt.recordingRuleDel)
	g.POST("/task-tpls/tags", rt.taskTplBindTags)
	const base = "/api/n9e/busi-group/1/"
	for _, tc := range []struct {
		method, path string
		model        any
	}{
		{"PUT", "recording-rules/fields", &models.RecordingRule{}},
		{"PUT", "alert-mutes/fields", &models.AlertMute{}},
		{"PUT", "alert-rules/fields", &models.AlertRule{}},
		{"DELETE", "alert-mutes", &models.AlertMute{}},
		{"DELETE", "recording-rules", &models.RecordingRule{}},
		{"POST", "task-tpls/tags", &models.TaskTpl{}},
	} {
		t.Run(tc.method+tc.path, func(t *testing.T) {
			f := map[string]any{"ids": []int{1, 2}, "fields": map[string]string{"note": "changed"}, "tags": []string{"changed"}}
			require.Equal(t, 403, archiveRequest(r, tc.method, base+tc.path, f, me.Username).Code)
			q := db.Model(tc.model)
			if tc.method == "POST" {
				q = q.Where("tags = ?", "initial")
			} else if tc.method == "PUT" {
				q = q.Where("note = ?", "unchanged")
			}
			var rows int64
			require.NoError(t, q.Count(&rows).Error)
			require.EqualValues(t, 2, rows)
			f["ids"] = []int{1}
			require.Equal(t, 200, archiveRequest(r, tc.method, base+tc.path, f, me.Username).Code)
			q = db.Model(tc.model)
			switch tc.method {
			case "POST":
				q = q.Where("tags LIKE ?", "%changed%")
			case "PUT":
				q = q.Where("note = ?", "changed")
			}
			require.NoError(t, q.Count(&rows).Error)
			require.EqualValues(t, 1, rows)
		})
	}
}

func TestTargetTagChoicesRespectMembershipAndExplicitIdents(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.Target{}, &models.TargetBusiGroup{}, &models.BusiGroupMember{}, &models.UserGroupMember{}))
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/targets"}))
	for i, ident := range []string{"office", "finance"} {
		require.NoError(t, db.Create(&models.Target{Ident: ident, Tags: "site=" + ident}).Error)
		require.NoError(t, db.Create(&models.TargetBusiGroup{TargetIdent: ident, GroupId: int64(i + 1)}).Error)
	}
	const path = "/api/n9e/targets/tags"
	r.GET(path, rt.auth(), rt.user(), rt.targetGetTags)
	tags := func(query string) string {
		t.Helper()
		resp := archiveRequest(r, "GET", path+query, nil, me.Username)
		require.Equal(t, 200, resp.Code, resp.Body.String())
		return resp.Body.String()
	}
	require.Contains(t, tags(""), "[]")
	require.NoError(t, db.Create(&models.UserGroupMember{UserId: me.Id, GroupId: 11}).Error)
	require.NoError(t, db.Create(&models.BusiGroupMember{BusiGroupId: 1, UserGroupId: 11, PermFlag: "ro"}).Error)
	for _, query := range []string{"", "?idents=office,finance"} {
		result := tags(query)
		require.Contains(t, result, "site=office")
		require.NotContains(t, result, "site=finance")
	}
	require.Contains(t, tags("?idents=finance"), "[]")
}

func TestTaskAndWorkflowViewsKeepCredentialsPrivate(t *testing.T) {
	_, rt, me := archiveTestRouter(t)
	c, _ := gin.CreateTestContext(httptest.NewRecorder())
	me.RolesLst = []string{me.Roles}
	c.Set("user", me)
	for _, edit := range []bool{false, true} {
		ops := []string{"/job-tasks", "/event-pipelines"}
		if edit {
			ops = append(ops, "/job-tasks/add", "/event-pipelines/put")
		}
		require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, ops))
		record := &models.TaskRecord{Script: "task", Args: "args", IbexAddress: "url", IbexAuthUser: "user", IbexAuthPass: "secret"}
		workflow := &models.EventPipeline{Nodes: []models.WorkflowNode{{}}}
		rt.limitTaskFields(c, []*models.TaskRecord{record})
		rt.limitPipelineFields(c, workflow)
		require.Empty(t, record.IbexAuthUser)
		require.Empty(t, record.IbexAuthPass)
		require.Equal(t, edit, record.Script != "")
		require.Equal(t, edit, record.Args != "")
		require.Equal(t, edit, record.IbexAddress != "")
		require.Equal(t, edit, len(workflow.Nodes) > 0)
	}
}

func TestClonesCheckEverySourceAndDestinationBeforeWriting(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.BusiGroup{}, &models.UserGroupMember{}, &models.BusiGroupMember{}, &models.Board{}, &models.BoardPayload{}, &models.AlertRule{}, &models.Target{}, &models.TargetBusiGroup{}))
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/dashboards", "/dashboards/add", "/alert-rules", "/alert-rules/add", "/targets"}))
	require.NoError(t, db.Create(&models.UserGroupMember{GroupId: 11, UserId: me.Id}).Error)
	for i, name := range []string{"office", "finance", "test"} {
		id := int64(i + 1)
		for _, obj := range []any{&models.BusiGroup{Id: id, Name: name}, &models.Board{Id: id, GroupId: id, Name: name}, &models.AlertRule{Id: id, GroupId: id, Name: name, Cate: "prometheus", RuleConfig: "{}", DatasourceIds: "[]"}, &models.Target{Ident: name}, &models.TargetBusiGroup{TargetIdent: name, GroupId: id}} {
			require.NoError(t, db.Create(obj).Error)
		}
		if id != 2 {
			require.NoError(t, db.Create(&models.BusiGroupMember{UserGroupId: 11, BusiGroupId: id, PermFlag: "rw"}).Error)
		}
	}
	g := r.Group("/api/n9e", rt.auth(), rt.user())
	g.POST("/busi-groups/boards/clones", rt.boardBatchClone)
	g.POST("/busi-groups/alert-rules/clones", rt.batchAlertRuleClone)
	g.POST("/busi-group/:id/alert-rules/clone", rt.bgrw(), rt.cloneToMachine)
	g.POST("/busi-group/:id/board/:bid/clone", rt.bgrw(), rt.boardClone)
	for _, tc := range []struct {
		path string
		data map[string]any
	}{
		{"/busi-group/1/board/2/clone", nil},
		{"/busi-group/1/alert-rules/clone", map[string]any{"ids": []int{1, 2}, "ident_list": []string{"office"}}},
		{"/busi-group/1/alert-rules/clone", map[string]any{"ids": []int{1}, "ident_list": []string{"finance"}}},
		{"/busi-groups/boards/clones", map[string]any{"board_ids": []int{1, 2}, "bgids": []int{3}}},
		{"/busi-groups/alert-rules/clones", map[string]any{"rule_ids": []int{1, 2}, "bgids": []int{3}}},
		{"/busi-groups/boards/clones", map[string]any{"board_ids": []int{1}, "bgids": []int{3, 2}}},
		{"/busi-groups/alert-rules/clones", map[string]any{"rule_ids": []int{1}, "bgids": []int{3, 2}}},
	} {
		w := archiveRequest(r, "POST", "/api/n9e"+tc.path, tc.data, me.Username)
		require.Equal(t, 403, w.Code, "%s %s", tc.path, w.Body.String())
	}
	for _, obj := range []any{&models.AlertRule{}, &models.Board{}} {
		var count int64
		require.NoError(t, db.Model(obj).Count(&count).Error)
		require.EqualValues(t, 3, count)
	}
	for _, path := range []string{"/busi-groups/boards/clones", "/busi-groups/alert-rules/clones"} {
		w := archiveRequest(r, "POST", "/api/n9e"+path, map[string]any{"board_ids": []int{1}, "rule_ids": []int{1}, "bgids": []int{3}}, me.Username)
		require.Equal(t, 200, w.Code, "%s %s", path, w.Body.String())
	}
	for _, obj := range []any{&models.AlertRule{}, &models.Board{}} {
		var count int64
		require.NoError(t, db.Model(obj).Where("group_id = 3").Count(&count).Error)
		require.EqualValues(t, 2, count)
	}
}

func TestAnonymousSharingRequiresIndependentPermissionAndIsClosedOnManagedSites(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.SiteAccessUser{}, &models.SourceToken{}, &models.Board{}, &models.AlertHisEvent{}, &models.BusiGroup{}, &models.BusiGroupMember{}, &models.UserGroupMember{}))
	for _, obj := range []any{&models.Board{Id: 1, Name: "board", GroupId: 1}, &models.AlertHisEvent{Id: 1, GroupId: 1}, &models.AlertHisEvent{Id: 2, GroupId: 2}, &models.BusiGroup{Id: 1, Name: "ok"}, &models.BusiGroup{Id: 2, Name: "private"}, &models.BusiGroupMember{UserGroupId: 4, BusiGroupId: 1, PermFlag: "rw"}, &models.UserGroupMember{UserId: me.Id, GroupId: 4}} {
		require.NoError(t, db.Create(obj).Error)
	}
	const path = "/api/n9e/source-token"
	r.POST(path, rt.auth(), rt.user(), rt.sourceTokenAdd)
	issue := func(kind, id string, want int) {
		t.Helper()
		w := archiveRequest(r, "POST", path, map[string]any{"source_type": kind, "source_id": id, "note": "test share", "expire_at": time.Now().Add(time.Hour).Unix()}, me.Username)
		require.Equal(t, want, w.Code, kind+" sharing status")
	}
	issue("event", "1", 403)
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/alert-his-events", "/dashboards/put"}))
	issue("event", "1", 403)
	issue("board", "1", 403)
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/alert-his-events", "/alert-his-events/export", "/dashboards/put", "/dashboards/share"}))
	issue("event", "2", 403)
	for _, kind := range []string{"board", "event"} {
		rt.Center.SiteAccess.Enable = true
		issue(kind, "1", 403)
		rt.Center.SiteAccess.Enable = false
		issue(kind, "1", 200)
	}
	var issued int64
	require.NoError(t, db.Model(&models.SourceToken{}).Count(&issued).Error)
	require.EqualValues(t, 2, issued)
}

func TestManagedTaskDetailChecksRecordAndLimitsFields(t *testing.T) {
	r, rt, me := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.TaskRecord{}, &imodels.TaskAction{}))
	require.NoError(t, db.Table("task_host_9").AutoMigrate(&imodels.TaskHost{}))
	require.NoError(t, db.Create(&models.TaskRecord{Id: 109, GroupId: 4, Title: "display-title", Script: "private-script", Args: "private-args", IbexAuthPass: "private-password"}).Error)
	require.NoError(t, db.Create(&imodels.TaskAction{Id: 109, Action: "pause"}).Error)
	require.NoError(t, db.Table("task_host_9").Create(&imodels.TaskHost{Id: 109, Host: "host-a", Status: "running", Stdout: "private-out", Stderr: "private-err"}).Error)
	me.RolesLst = []string{me.Roles}
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, cconf.EmployeeOperations()))
	for _, path := range []string{"", "/stdout", "/host/:host/stderr", "/action", "/host/:host/action"} {
		method := "GET"
		if strings.HasSuffix(path, "/action") {
			method = "PUT"
		}
		r.Handle(method, "/api/n9e"+managedTaskPath+path, func(c *gin.Context) {
			c.Set("user", me)
			rt.checkManagedTask(c)
		}, func(c *gin.Context) { c.String(200, "private-ibex-response") })
	}
	request := func(method, path string) *httptest.ResponseRecorder {
		return archiveRequest(r, method, "/api/n9e/busi-group/"+path, nil, "")
	}
	visible := request("GET", "4/task/109")
	require.Equal(t, 200, visible.Code)
	for _, allowed := range []string{"display-title", "host-a", "running", "pause"} {
		require.Contains(t, visible.Body.String(), allowed)
	}
	require.NotContains(t, visible.Body.String(), "private-")
	require.Equal(t, 403, request("GET", "4/task/109/stdout").Code)
	require.Equal(t, 403, request("GET", "4/task/109/host/host-a/stderr").Code)
	require.Equal(t, 403, request("PUT", "4/task/109/action").Code)
	require.NoError(t, models.RoleOperationBind(rt.Ctx, me.Roles, []string{"/job-tasks", "/job-tasks/add", "/job-tasks/put"}))
	require.Contains(t, request("GET", "4/task/109").Body.String(), "private-ibex-response")
	require.Equal(t, 403, request("GET", "5/task/109").Code)
	require.Equal(t, 403, request("GET", "4/task/110").Code)
	require.Equal(t, 403, request("GET", "5/task/109/stdout").Code)
	require.Equal(t, 403, request("PUT", "5/task/109/action").Code)
	require.Equal(t, 403, request("PUT", "4/task/109/host/host-b/action").Code)
}
