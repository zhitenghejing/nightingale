package router

import (
	"net/http"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ginx"
	"github.com/gin-gonic/gin"
)

func (rt *Router) operationOfRole(c *gin.Context) {
	var (
		role           *models.Role
		err            error
		res            []string
		roleOperations []string
	)

	id := ginx.UrlParamInt64(c, "id")
	role, err = models.RoleGet(rt.Ctx, "id=?", id)
	ginx.Dangerous(err)
	if role == nil {
		ginx.Bomb(http.StatusOK, "role not found")
	}

	if role.Name == "Admin" {
		for _, ops := range cconf.Operations.Ops {
			for i := range ops.Ops {
				res = append(res, ops.Ops[i].Name)
			}
		}
	} else {
		roleOperations, err = models.OperationsOfRole(rt.Ctx, []string{role.Name})
		res = roleOperations
	}

	ginx.NewRender(c).Data(res, err)
}

func (rt *Router) roleBindOperation(c *gin.Context) {
	id := ginx.UrlParamInt64(c, "id")
	role, err := models.RoleGet(rt.Ctx, "id=?", id)
	ginx.Dangerous(err)
	if role == nil {
		ginx.Bomb(http.StatusOK, "role not found")
	}

	if role.Name == "Admin" {
		ginx.Bomb(http.StatusOK, "admin role can not be modified")
	}

	var ops []string
	ginx.BindJSON(c, &ops)

	if ops == nil {
		ginx.Bomb(http.StatusBadRequest, "operations must be a list")
	}
	business, err := cconf.MaintainerOperations()
	ginx.Dangerous(err)
	known := map[string]bool{}
	for _, op := range cconf.GetAllOps(rt.Operations.Ops) {
		known[op.Name] = true
	}
	unique := make([]string, 0, len(ops))
	seen := map[string]bool{}
	for _, op := range ops {
		if !known[op] {
			ginx.Bomb(http.StatusBadRequest, "unknown operation")
		}
		if _, allowed := business[op]; cconf.IsSiteRole(role.Name) && !allowed {
			ginx.Bomb(http.StatusForbidden, "site roles are limited to business operations")
		}
		if !seen[op] {
			unique = append(unique, op)
			seen[op] = true
		}
	}
	// Preserve legacy/extension operations outside this edition's catalog,
	// without letting the client introduce arbitrary new keys.
	if !cconf.IsSiteRole(role.Name) {
		previous, err := models.OperationsOfRole(rt.Ctx, []string{role.Name})
		ginx.Dangerous(err)
		for _, op := range previous {
			if !known[op] {
				unique = append(unique, op)
			}
		}
	}
	ginx.NewRender(c).Message(role.BindOperations(rt.Ctx, unique))
}

func (rt *Router) operations(c *gin.Context) {
	business, err := cconf.MaintainerOperations()
	ginx.Dangerous(err)
	var ops []cconf.Ops
	for _, v := range rt.Operations.Ops {
		newOp := cconf.Ops{
			Name:  v.Name,
			Cname: translateText(c.GetHeader("X-Language"), v.Cname),
			Ops:   []cconf.SingleOp{},
		}
		for i := range v.Ops {
			_, isBusiness := business[v.Ops[i].Name]
			op := cconf.SingleOp{
				Business: isBusiness, Level: cconf.OperationLevel(v.Ops[i].Name, isBusiness),
				Name:  v.Ops[i].Name,
				Cname: translateText(c.GetHeader("X-Language"), v.Ops[i].Cname),
			}
			newOp.Ops = append(newOp.Ops, op)
		}
		ops = append(ops, newOp)
	}
	ginx.NewRender(c).Data(ops, nil)
}
