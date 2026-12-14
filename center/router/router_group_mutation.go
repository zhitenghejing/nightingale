package router

import (
	"net/http"

	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/ginx"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// Validate the whole batch under a lock before applying its first change.
// The URL group is verified by bgrw; never trust a group sent in the body.
func (rt *Router) mutateGroupRows(c *gin.Context, table any, ids []int64, apply func(*nctx.Context) error) error {
	group := ginx.UrlParamInt64(c, "id")
	if len(ids) == 0 {
		ginx.Bomb(http.StatusBadRequest, "ids empty")
	}
	return models.DB(rt.Ctx).Transaction(func(tx *gorm.DB) error {
		var owned []int64
		if err := tx.Model(table).Clauses(clause.Locking{Strength: "UPDATE"}).Where("group_id = ? AND id IN ?", group, ids).Order("id").Pluck("id", &owned).Error; err != nil {
			return err
		}
		if len(owned) != len(ids) {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
		ctx := rt.Ctx.WithContext(c.Request.Context())
		ctx.SetDB(tx)
		return apply(ctx)
	})
}
