package router

import (
	"fmt"
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
)

func TestAlertRuleReadScope(t *testing.T) {
	r, rt, first := archiveTestRouter(t)
	db := rt.Ctx.DB
	require.NoError(t, db.AutoMigrate(&models.UserGroup{}, &models.UserGroupMember{}, &models.BusiGroup{}, &models.BusiGroupMember{}, &models.AlertRule{}, &models.AlertCurEvent{}))
	require.NoError(t, models.RoleOperationBind(rt.Ctx, first.Roles, []string{"/alert-rules"}))
	second := &models.User{Username: "second-reader", Roles: first.Roles}
	admin := &models.User{Username: "rule-admin", Roles: models.AdminRole}
	require.NoError(t, db.Create(second).Error)
	require.NoError(t, db.Create(admin).Error)
	for i, reader := range []*models.User{first, second} {
		id := int64(i + 1)
		require.NoError(t, db.Create(&models.BusiGroup{Id: id, Name: fmt.Sprintf("business-%d", id)}).Error)
		require.NoError(t, db.Create(&models.UserGroup{Id: 10 + id, Name: fmt.Sprintf("team-%d", id)}).Error)
		require.NoError(t, db.Create(&models.UserGroupMember{GroupId: 10 + id, UserId: reader.Id}).Error)
		require.NoError(t, db.Create(&models.BusiGroupMember{BusiGroupId: id, UserGroupId: 10 + id, PermFlag: "ro"}).Error)
		require.NoError(t, db.Create(&models.AlertRule{Id: 100 + id, GroupId: id, Name: fmt.Sprintf("scope-rule-%d", id), Callbacks: "private-callback"}).Error)
	}
	rt.AlertRuleModifyHook = func(*models.AlertRule) {}
	g := r.Group("/api/n9e", rt.auth(), rt.user(), rt.perm("/alert-rules"))
	g.GET("/busi-group/:id/alert-rules", rt.alertRuleGets)
	g.GET("/busi-groups/alert-rules", rt.alertRuleGetsByGids)
	g.GET("/alert-rule/:arid", rt.alertRuleGet)
	g.GET("/alert-rule/:arid/pure", rt.alertRulePureGet)

	read := func(t *testing.T, user, path string, code int, one, two bool) {
		t.Helper()
		w := archiveRequest(r, "GET", "/api/n9e/"+path, nil, user)
		require.Equal(t, code, w.Code, "%s %s", user, path)
		for marker, visible := range map[string]bool{"scope-rule-1": one, "scope-rule-2": two} {
			if visible {
				require.Contains(t, w.Body.String(), marker)
			} else {
				require.NotContains(t, w.Body.String(), marker)
			}
		}
		if user != admin.Username {
			require.NotContains(t, w.Body.String(), "private-callback")
		}
	}
	for _, path := range []string{"busi-group/%d/alert-rules", "busi-groups/alert-rules?gids=%d", "alert-rule/10%d", "alert-rule/10%d/pure"} {
		t.Run(path, func(t *testing.T) {
			for i, user := range []string{first.Username, second.Username} {
				read(t, user, fmt.Sprintf(path, i+1), 200, i == 0, i == 1)
				read(t, user, fmt.Sprintf(path, 2-i), 403, false, false)
				read(t, admin.Username, fmt.Sprintf(path, i+1), 200, i == 0, i == 1)
			}
		})
	}
	// The edge lookup has no UI session and must keep its existing contract.
	r.GET("/v1/n9e/alert-rule/:arid", rt.alertRuleGetByService)
	service := archiveRequest(r, "GET", "/v1/n9e/alert-rule/101", nil, "")
	require.Equal(t, 200, service.Code)
	require.Contains(t, service.Body.String(), "scope-rule-1")
	require.NotContains(t, service.Body.String(), "private-callback")
	const all = "busi-groups/alert-rules"
	read(t, first.Username, all, 200, true, false)
	read(t, second.Username, all, 200, false, true)
	read(t, first.Username, all+"?gids=1,2", 403, false, false)
	read(t, admin.Username, all, 200, true, true)
	require.NoError(t, db.Where("user_id = ?", first.Id).Delete(&models.UserGroupMember{}).Error)
	read(t, first.Username, all, 200, false, false)
	read(t, first.Username, "busi-group/1/alert-rules", 403, false, false)
	read(t, first.Username, "alert-rule/101", 403, false, false)
}
