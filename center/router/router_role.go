package router

import (
	"net/http"
	"slices"
	"strings"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ginx"

	"github.com/gin-gonic/gin"
)

func (rt *Router) rolesGets(c *gin.Context) {
	lst, err := models.RoleGetsAll(rt.Ctx)
	ginx.NewRender(c).Data(lst, err)
}

// Admin always has the application catalog, including operations that have
// never been assigned to any role in role_operation.
func (rt *Router) adminOperations() []string {
	var names []string
	for _, group := range rt.Operations.Ops {
		for _, op := range group.Ops {
			names = append(names, op.Name)
		}
	}
	return names
}

func (rt *Router) permsGets(c *gin.Context) {
	user := c.MustGet("user").(*models.User)
	if user.IsAdmin() {
		ginx.NewRender(c).Data(rt.adminOperations(), nil)
		return
	}

	lst, err := models.OperationsOfRole(rt.Ctx, strings.Fields(user.Roles))
	if identity, ok := siteaccess.ManagedIdentity(c.Request.Context()); ok {
		if identity.LocalWeb {
			operations, catalogErr := cconf.MaintainerOperations()
			ginx.Dangerous(catalogErr)
			lst = slices.DeleteFunc(lst, func(op string) bool {
				_, permitted := operations[op]
				return !permitted
			})
		} else {
			lst = slices.DeleteFunc(lst, func(op string) bool { return !siteaccess.NativeOperation(op) })
		}
		lst = append(lst, "/landing")
	} else if err == nil {
		lst = rt.withLegacyCMDB(c, user, lst)
	}
	ginx.NewRender(c).Data(lst, err)
}

func validateRoleName(name string) {
	if len([]rune(name)) > 191 || len(strings.Fields(name)) != 1 || strings.TrimSpace(name) != name || strings.EqualFold(name, models.AdminRole) {
		ginx.Bomb(http.StatusBadRequest, "invalid role name")
	}
}

// 创建角色
func (rt *Router) roleAdd(c *gin.Context) {
	var f models.Role
	ginx.BindJSON(c, &f)

	validateRoleName(f.Name)
	f.Id = 0
	err := f.Add(rt.Ctx)
	ginx.NewRender(c).Message(err)
}

// 更新角色
func (rt *Router) rolePut(c *gin.Context) {
	var f models.Role
	ginx.BindJSON(c, &f)
	oldRule, err := models.RoleGet(rt.Ctx, "id=?", f.Id)
	ginx.Dangerous(err)

	if oldRule == nil {
		ginx.Bomb(http.StatusOK, "role not found")
	}

	if oldRule.Name == "Admin" {
		ginx.Bomb(http.StatusOK, "admin role can not be modified")
	}
	if cconf.IsSiteRole(oldRule.Name) && f.Name != oldRule.Name {
		ginx.Bomb(http.StatusForbidden, "built-in site role cannot be renamed")
	}

	if oldRule.Name != f.Name {
		validateRoleName(f.Name)
		// name changed, check duplication
		num, err := models.RoleCount(rt.Ctx, "name=? and id<>?", f.Name, oldRule.Id)
		ginx.Dangerous(err)

		if num > 0 {
			ginx.Bomb(http.StatusOK, "role name already exists")
		}
	}

	ginx.NewRender(c).Message(oldRule.UpdateDefinition(rt.Ctx, f.Name, f.Note))
}

func (rt *Router) roleDel(c *gin.Context) {
	id := ginx.UrlParamInt64(c, "id")
	target, err := models.RoleGet(rt.Ctx, "id=?", id)
	ginx.Dangerous(err)

	if target == nil {
		ginx.NewRender(c).Message(nil)
		return
	}
	if target.Name == "Admin" || cconf.IsSiteRole(target.Name) {
		ginx.Bomb(http.StatusForbidden, "built-in role cannot be deleted")
	}

	ginx.NewRender(c).Message(target.Del(rt.Ctx))
}

// 角色列表
func (rt *Router) roleGets(c *gin.Context) {
	lst, err := models.RoleGetsAll(rt.Ctx)
	ginx.NewRender(c).Data(lst, err)
}

func (rt *Router) allPerms(c *gin.Context) {
	roles, err := models.RoleGetsAll(rt.Ctx)
	ginx.Dangerous(err)
	m := make(map[string][]string)
	for _, r := range roles {
		lst, err := rt.roleOperations(r.Name)
		if err != nil {
			continue
		}
		m[r.Name] = lst
	}

	ginx.NewRender(c).Data(m, err)
}

// The user editor also needs the role names when assigning accounts.
func (rt *Router) roleListPermission() gin.HandlerFunc {
	return func(c *gin.Context) {
		me := c.MustGet("user").(*models.User)
		if !me.IsAdmin() {
			ops, err := models.OperationsOfRole(rt.Ctx, me.RolesLst)
			ginx.Dangerous(err)
			if !slices.Contains(ops, "/roles") && !slices.Contains(ops, "/users/add") && !slices.Contains(ops, "/users/put") {
				ginx.Bomb(http.StatusForbidden, "forbidden")
			}
		}
		c.Next()
	}
}
