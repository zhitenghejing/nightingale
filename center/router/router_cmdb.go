package router

import (
	"net/http"
	"slices"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/cmdb"
	"github.com/gin-gonic/gin"
	"github.com/toolkits/pkg/ginx"
)

func (rt *Router) configCMDB(r *gin.Engine) {
	if rt.CMDB == nil {
		return
	}
	r.Any("/api/cmdb/*path", rt.auth(), rt.user(), func(c *gin.Context) {
		me := c.MustGet("user").(*models.User)
		user := cmdb.User{ID: me.Id, Name: me.Username, Admin: me.IsAdmin(), Disabled: me.Disabled}
		if c.Request.Method == http.MethodGet && c.Param("path") == "/rack-alerts" {
			rt.cmdbRackAlerts(c, user)
			return
		}
		if me.IsAdmin() {
			rt.CMDB.ServeUser(c.Writer, c.Request, user)
			return
		}
		ops, err := models.OperationsOfRole(rt.Ctx, me.RolesLst)
		ginx.Dangerous(err)
		if _, managed := siteaccess.ManagedIdentity(c.Request.Context()); !managed {
			ops = rt.withLegacyCMDB(c, me, ops)
		}
		can := func(op string) bool { return slices.Contains(ops, "/targets/cmdb"+op) }
		rt.CMDB.ServeManagedUser(c.Writer, c.Request, user, cmdb.Access{
			Read: can(""), Create: can("/add"), Edit: can("/put"), Delete: can("/del"),
			Import: can("/import"), Export: can("/export"), Purge: can("/purge"), Restore: can("/restore"),
		})
	})
}

// Keep explicit local ACLs and the role editor in agreement. Recovery and
// permanent deletion now require their own role grants in Nightingale.
func (rt *Router) withLegacyCMDB(c *gin.Context, me *models.User, ops []string) []string {
	if rt.CMDB == nil || rt.CMDB.Store == nil {
		return ops
	}
	acl, err := rt.CMDB.Store.LegacyAccess(c.Request.Context(), cmdb.User{ID: me.Id, Disabled: me.Disabled})
	if err != nil {
		// A failed optional inventory must not block other modules or grant access.
		return ops
	}
	add := func(allowed bool, name string) {
		if allowed && !slices.Contains(ops, name) {
			ops = append(ops, name)
		}
	}
	add(acl.Read, "/targets/cmdb")
	add(acl.Read, "/targets/racks")
	add(acl.Create, "/targets/cmdb/add")
	add(acl.Edit, "/targets/cmdb/put")
	add(acl.Delete, "/targets/cmdb/del")
	add(acl.Import, "/targets/cmdb/import")
	add(acl.Export, "/targets/cmdb/export")
	return ops
}
