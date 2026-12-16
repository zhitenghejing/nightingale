package router

import (
	"net/http"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/cmdb"
	"github.com/ccfos/nightingale/v6/pkg/ginx"
	"github.com/gin-gonic/gin"
)

type rackAlert = cmdb.RackAlert

func (rt *Router) cmdbRackAlerts(c *gin.Context, user cmdb.User) {
	c.Header("Cache-Control", "no-store")
	identity, managed := siteaccess.ManagedIdentity(c.Request.Context())
	var allowed bool
	var err error
	if managed && identity.LocalWeb {
		allowed, err = c.MustGet("user").(*models.User).CheckPerm(rt.Ctx, "/alert-cur-events")
	} else {
		allowed, err = rt.CMDB.Store.CanRead(c.Request.Context(), user)
		if !allowed && err == nil {
			me := c.MustGet("user").(*models.User)
			allowed, err = me.CheckPerm(rt.Ctx, "/targets/racks")
			if allowed && err == nil {
				allowed, err = me.CheckPerm(rt.Ctx, "/alert-cur-events")
			}
		}
	}
	ginx.Dangerous(err)
	if !allowed {
		ginx.Bomb(http.StatusForbidden, "没有该 CMDB 操作权限，请联系管理员授权")
	}
	alerts, err := rt.readCMDBRackAlerts(c, user)
	ginx.NewRender(c).Data(alerts, err)
}

func (rt *Router) readCMDBRackAlerts(c *gin.Context, user cmdb.User) (map[string][]rackAlert, error) {
	result := make(map[string][]rackAlert)
	query := rt.Ctx.DB.WithContext(c.Request.Context()).Model(&models.AlertCurEvent{})
	// The detail page requires business-group access even when the global event list is open.
	if !user.Admin {
		groups, err := models.MyBusiGroupIds(rt.Ctx, user.ID)
		if err != nil || len(groups) == 0 {
			return result, err
		}
		query = query.Where("alert_cur_event.group_id IN ?", groups)
	}
	devices, err := rt.CMDB.Store.Assets(false)
	if err != nil {
		return nil, err
	}
	query, err = rt.scopeDeviceEventDatasources(c, query)
	if err != nil {
		return nil, err
	}
	return cmdb.ReadRackAlerts(query, devices)
}
