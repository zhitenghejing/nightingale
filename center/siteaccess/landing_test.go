package siteaccess_test

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"testing/fstest"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/center/router"
	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/memsto"
	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestRemoteEmployeeLanding(t *testing.T) {
	s, db, request := siteaccess.EmployeeIngress(t)
	require.NoError(t, db.AutoMigrate(&models.AlertHisEvent{}))
	rt := &router.Router{Ctx: nctx.NewContext(t.Context(), db, true), UserCache: &memsto.UserCacheType{}, SiteAccess: s}
	rt.Center.SiteAccess.Enable = true
	rt.Config(gin.New())
	ingress := gin.New()
	s.Register(ingress, http.FS(fstest.MapFS{}))
	call := func(method, p string, status int) string {
		t.Helper()
		w := httptest.NewRecorder()
		ingress.ServeHTTP(w, request(method, p))
		require.Equal(t, status, w.Code, p)
		return w.Body.String()
	}
	for _, p := range []string{"/landing/alerts", "/targets/device-metrics", "/collection/features", "/agents/categraf/meta", "/landing/alert-transitions"} {
		call("POST", p, 404)
	}
	call("GET", "/agents/categraf/install.sh", 404)
	call("GET", "/collection/devices", 404)
	require.Contains(t, call("GET", "/self/profile", 200), `"person_type":"employee"`)
	alerts := call("GET", "/landing/alerts", 200)
	require.Contains(t, alerts, `"total":1`)
	require.Contains(t, alerts, "known")
	require.NotContains(t, alerts, "secret")
	call("GET", "/landing/alerts?bgid=2", 403)
	call("GET", "/landing/alert-transitions?bgid=2", 403)
	require.NotContains(t, call("GET", "/agents/categraf/meta", 200), "script_url")
	require.Contains(t, call("GET", "/collection/features", 200), `"enabled":false`)
	call("GET", "/targets/device-metrics?ident=device2", 404)
	call("GET", "/targets/device-metrics?ident=unassigned", 404)
	call("GET", "/targets/device-metrics?ident=device1", 503)
	call("GET", "/targets/device-metrics?device_id=1", 403)
	require.NoError(t, db.Delete(&models.AlertCurEvent{}, 1).Error)
	require.Contains(t, call("GET", "/landing/alerts?bgid=1", 200), `"total":0`)
	require.NoError(t, db.Where("operation = ?", "/alert-his-events").Delete(&models.RoleOperation{}).Error)
	require.Contains(t, call("GET", "/landing/alerts", 200), `"trend":null`)
	call("GET", "/landing/alert-transitions", 403)
	require.NoError(t, db.Where("operation = ?", "/targets").Delete(&models.RoleOperation{}).Error)
	for _, path := range []string{"/targets/device-metrics?ident=device1", "/agents/categraf/meta", "/collection/features"} {
		call("GET", path, 403)
	}
	require.NoError(t, db.Create(&models.RoleOperation{RoleName: cconf.EmployeeRole, Operation: "/targets"}).Error)
	require.NoError(t, db.Where("group_id = ?", 7).Delete(&models.UserGroupMember{}).Error)
	call("GET", "/targets/device-metrics?ident=device1", 403)
	call("GET", "/landing/alerts", 403)
}
