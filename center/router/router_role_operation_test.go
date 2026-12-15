package router

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestAdminPermissionsUseFullCatalogAcrossViews(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&models.Role{}, &models.RoleOperation{}))
	require.NoError(t, db.Create(&[]models.Role{{Id: 1, Name: models.AdminRole}, {Id: 2, Name: cconf.EmployeeRole}}).Error)
	require.NoError(t, db.Create(&models.RoleOperation{RoleName: cconf.EmployeeRole, Operation: "/targets"}).Error)

	rt := Router{Ctx: &ctx.Context{DB: db, IsCenter: true}, Operations: cconf.Operation{Ops: []cconf.Ops{
		{Ops: []cconf.SingleOp{{Name: "/targets"}}},
		{Ops: []cconf.SingleOp{{Name: "/roles"}, {Name: "/system/sso-settings"}}},
	}}}
	routes := gin.New()
	routes.Use(func(c *gin.Context) {
		c.Set("user", &models.User{Roles: models.AdminRole, RolesLst: []string{models.AdminRole}})
	})
	routes.GET("/auth/perms", rt.allPerms)
	routes.GET("/self/perms", rt.permsGets)
	routes.GET("/role/:id/ops", rt.operationOfRole)
	read := func(path string, dest any) {
		t.Helper()
		rec := httptest.NewRecorder()
		routes.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, path, nil))
		require.Equal(t, http.StatusOK, rec.Code)
		envelope := struct{ Dat any }{dest}
		require.NoError(t, json.Unmarshal(rec.Body.Bytes(), &envelope))
	}
	want := []string{"/targets", "/roles", "/system/sso-settings"}
	var byRole map[string][]string
	read("/auth/perms", &byRole)
	require.ElementsMatch(t, want, byRole[models.AdminRole])
	require.Equal(t, []string{"/targets"}, byRole[cconf.EmployeeRole])
	for _, path := range []string{"/self/perms", "/role/1/ops"} {
		var ops []string
		read(path, &ops)
		require.ElementsMatch(t, want, ops)
	}
}
