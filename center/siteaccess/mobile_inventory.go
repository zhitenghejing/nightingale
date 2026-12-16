package siteaccess

import (
	"net/http"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/cmdb"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

func (s *Service) readMobileInventory(section string) gin.HandlerFunc {
	return func(c *gin.Context) {
		auth, err := s.requestAccess(c, "mobile")
		if err != nil {
			report(c, err)
			return
		}
		ctx := c.Request.Context()
		db := s.db.WithContext(ctx)
		store := &cmdb.Store{DB: db}
		// Managed mobile requests use the same explicit role as managed Web.
		// Neither the local legacy ACL nor an alert-only grant opens the inventory.
		mctx := nctx.NewContext(ctx, db, true)
		allowed, err := auth.user.CheckPerm(mctx, "/targets/cmdb")
		if err != nil {
			report(c, err)
			return
		}
		c.Header("Cache-Control", "no-store")

		if section == "access" {
			c.JSON(http.StatusOK, gin.H{"permissions": gin.H{"read": allowed}})
			return
		}
		if !allowed {
			report(c, errForbidden)
			return
		}

		var result interface{}
		switch section {
		case "devices":
			cursor := c.Query("cursor")
			if cursor != "" {
				if _, parseErr := uuid.Parse(cursor); parseErr != nil || len(cursor) != 36 {
					report(c, errInput)
					return
				}
			}
			page, readErr := store.MobileAssets(ctx, cursor)
			if readErr != nil {
				report(c, readErr)
				return
			}
			c.Set("mobileRows", len(page.List))
			result = page
		case "catalog":
			result, err = store.Catalog(ctx)
		case "rack-alerts":
			racks, permErr := auth.user.CheckPerm(mctx, "/targets/racks")
			if permErr != nil {
				report(c, permErr)
				return
			}
			if !racks {
				report(c, errForbidden)
				return
			}
			groups, groupErr := auth.groups(ctx, db, opAlerts, false)
			if groupErr != nil {
				report(c, groupErr)
				return
			}
			var devices []cmdb.Document
			devices, err = store.Assets(false)
			if err == nil {
				query := db.Model(&models.AlertCurEvent{}).Where("alert_cur_event.group_id > 0 AND alert_cur_event.group_id IN ?", groups)
				result, err = cmdb.ReadRackAlerts(query, devices)
			}
		default:
			c.Status(http.StatusNotFound)
			return
		}
		if err != nil {
			report(c, err)
			return
		}
		c.JSON(http.StatusOK, result)
	}
}
