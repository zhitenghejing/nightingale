package siteaccess

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

var (
	errConflict = errors.New("target note changed")
	errInput    = errors.New("invalid request")
)

type alertSummary struct {
	ID          int64  `json:"id" gorm:"column:id"`
	RuleName    string `json:"ruleName"`
	Severity    int    `json:"severity"`
	GroupID     int64  `json:"groupId"`
	TriggerTime int64  `json:"triggerTime"`
}

type targetRow struct {
	ID       int64 `gorm:"column:id"`
	Ident    string
	Note     string
	UpdateAt int64
}

type targetSummary struct {
	ID      int64   `json:"id"`
	Ident   string  `json:"ident"`
	Note    *string `json:"note,omitempty"`
	Version string  `json:"version,omitempty"`
	CanEdit bool    `json:"canEdit,omitempty"`
}

func (row targetRow) summary(channel string) targetSummary {
	result := targetSummary{ID: row.ID, Ident: row.Ident}
	if channel == "web" {
		result.Note = &row.Note
		result.Version = digest(strconv.FormatInt(row.ID, 10) + "\n" + strconv.FormatInt(row.UpdateAt, 10) + "\n" + row.Note)
	}
	return result
}

// A channel-only grant covers just its own read endpoints. It cannot grant a
// native role, override a local assignment, or bypass the group intersection.
func (a access) channelRead(operation string) bool {
	if !a.link.ChannelOnly || !a.link.Generated || a.link.GroupID <= 0 || a.link.LocalWeb || a.user.Roles != "" {
		return false
	}
	switch a.grant.Channel {
	case "mobile":
		return operation == opAlerts || operation == opTargets
	case "notify":
		return operation == opAlerts
	}
	return false
}

func (a access) groups(ctx context.Context, db *gorm.DB, operation string, write bool) ([]int64, error) {
	local, err := a.localGroups(ctx, db, operation, write)
	if len(local) > 0 || (err != nil && !errors.Is(err, errForbidden)) {
		return local, err
	}
	if write || a.mobileRole == "" || a.mobileTeam == "" || (operation != opAlerts && operation != opTargets) {
		return local, err
	}
	mctx := nctx.NewContext(ctx, db, true)
	allowed, lookupErr := models.RoleHasOperation(mctx, []string{a.mobileRole}, operation)
	if lookupErr != nil {
		return nil, lookupErr
	}
	if !allowed {
		return local, err
	}
	var groups []int64
	lookupErr = db.WithContext(ctx).Model(&models.BusiGroupMember{}).
		Joins("JOIN user_group ON user_group.id = busi_group_member.user_group_id").
		Where("user_group.name = ? AND perm_flag = ? AND busi_group_id IN ?", a.mobileTeam, "ro", a.grant.GroupIDs).
		Pluck("busi_group_id", &groups).Error
	if lookupErr == nil && len(groups) == 0 {
		return local, err
	}
	return groups, lookupErr
}

func (a access) localGroups(ctx context.Context, db *gorm.DB, operation string, write bool) ([]int64, error) {
	mctx := nctx.NewContext(ctx, db, true)
	if write || !a.channelRead(operation) {
		allowed, err := a.user.CheckPerm(mctx, operation)
		if err != nil {
			return nil, err
		}
		if !allowed {
			return nil, errForbidden
		}
	}
	if a.user.IsAdmin() {
		return a.grant.GroupIDs, nil // Even an approved local administrator stays in the channel scope.
	}
	teams, err := a.teams(mctx)
	if err != nil {
		return nil, err
	}
	var flags []string
	if write {
		flags = []string{"rw"}
	}
	local, err := models.BusiGroupIds(mctx, teams, flags...)
	if err != nil {
		return nil, err
	}
	intersection := make([]int64, 0, len(local))
	for _, id := range local {
		if id > 0 && (a.grant.localWeb() || slices.Contains(a.grant.GroupIDs, id)) && !slices.Contains(intersection, id) {
			intersection = append(intersection, id)
		}
	}
	return intersection, nil
}

func (a access) teams(ctx *nctx.Context) ([]int64, error) {
	teams, err := models.MyGroupIds(ctx, a.user.Id)
	if err == nil && a.link.GroupID > 0 {
		switch {
		case a.grant.localWeb():
			teams = slices.DeleteFunc(teams, func(id int64) bool { return id == a.link.GroupID })
		case a.link.LocalWeb && !slices.Contains(teams, a.link.GroupID):
			// Keep the machine-channel projection independent of native Web ACLs.
			teams = append(teams, a.link.GroupID)
		}
	}
	return teams, err
}

func recordID(raw string) (int64, error) {
	if raw == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id <= 0 {
		return 0, errInput
	}
	return id, nil
}

func pageBounds(c *gin.Context) (int, int, error) {
	page, err := strconv.Atoi(c.DefaultQuery("page", "1"))
	if err != nil || page < 1 || page > 100000 {
		return 0, 0, errInput
	}
	limit, err := strconv.Atoi(c.DefaultQuery("limit", "25"))
	if err != nil || limit < 1 || limit > 100 {
		return 0, 0, errInput
	}
	return page, limit, nil
}

func (s *Service) readAlerts(channel string) gin.HandlerFunc {
	return func(c *gin.Context) {
		auth, err := s.requestAccess(c, channel)
		if err != nil {
			report(c, err)
			return
		}
		ctx := c.Request.Context()
		groups, err := auth.groups(ctx, s.db, opAlerts, false)
		if err != nil {
			report(c, err)
			return
		}
		id, err := recordID(c.Param("id"))
		if err != nil {
			report(c, err)
			return
		}
		query := s.db.WithContext(ctx).Model(&models.AlertCurEvent{}).Where("group_id > 0 AND group_id IN ?", groups)
		c.Header("Cache-Control", "no-store")
		const projection = "id, rule_name, severity, group_id, trigger_time"
		if id > 0 {
			var row alertSummary
			if err := query.Select(projection).Where("id = ?", id).Take(&row).Error; err != nil {
				report(c, err)
				return
			}
			c.JSON(http.StatusOK, row)
			return
		}
		page, limit, err := pageBounds(c)
		if err != nil {
			report(c, err)
			return
		}
		var total int64
		var rows = make([]alertSummary, 0)
		if err := query.Count(&total).Error; err != nil {
			report(c, err)
			return
		}
		if err := query.Select(projection).Order("id DESC").Limit(limit).Offset((page - 1) * limit).Scan(&rows).Error; err != nil {
			report(c, err)
			return
		}
		if channel == "mobile" {
			c.Set("mobileRows", len(rows))
		}
		c.JSON(http.StatusOK, gin.H{"list": rows, "total": total, "page": page, "limit": limit})
	}
}

func targets(db *gorm.DB, groups []int64) *gorm.DB {
	scope := db.Model(&models.TargetBusiGroup{}).Select("target_ident").Where("group_id > 0 AND group_id IN ?", groups)
	return models.MonitorFilterTargets(db.Model(&models.Target{})).Where("ident IN (?)", scope)
}

func (s *Service) readTargets(channel string) gin.HandlerFunc {
	return func(c *gin.Context) {
		auth, err := s.requestAccess(c, channel)
		if err != nil {
			report(c, err)
			return
		}
		ctx := c.Request.Context()
		groups, err := auth.groups(ctx, s.db, opTargets, false)
		if err != nil {
			report(c, err)
			return
		}
		id, err := recordID(c.Param("id"))
		if err != nil {
			report(c, err)
			return
		}
		query := targets(s.db.WithContext(ctx), groups)
		c.Header("Cache-Control", "no-store")
		const projection = "id, ident, note, update_at"
		if id > 0 {
			var row targetRow
			if err := query.Select(projection).Where("id = ?", id).Take(&row).Error; err != nil {
				report(c, err)
				return
			}
			view := row.summary(channel)
			if channel == "web" && models.MonitorGuardTargets(s.db.WithContext(ctx), []string{row.Ident}) == nil {
				if writable, err := auth.groups(ctx, s.db, opNote, true); err == nil && len(writable) > 0 {
					var count int64
					_ = targets(s.db.WithContext(ctx), writable).Where("id = ?", id).Count(&count).Error
					view.CanEdit = count > 0
				}
			}
			c.JSON(http.StatusOK, view)
			return
		}
		page, limit, err := pageBounds(c)
		if err != nil {
			report(c, err)
			return
		}
		var total int64
		var rows []targetRow
		if err := query.Count(&total).Error; err != nil {
			report(c, err)
			return
		}
		if err := query.Select(projection).Order("id DESC").Limit(limit).Offset((page - 1) * limit).Scan(&rows).Error; err != nil {
			report(c, err)
			return
		}
		items := make([]targetSummary, 0, len(rows))
		for _, row := range rows {
			items = append(items, row.summary(channel))
		}
		c.JSON(http.StatusOK, gin.H{"list": items, "total": total, "page": page, "limit": limit})
	}
}

type noteRequest struct {
	Note    *string `json:"note"`
	Version string  `json:"version"`
}

func (s *Service) updateNote(c *gin.Context) {
	if c.GetHeader("Origin") != s.cfg.RemoteOrigin {
		report(c, errForbidden)
		return
	}
	actor, err := s.verifyActor(c.Request, "web", time.Now())
	if err != nil {
		report(c, err)
		return
	}
	if err := s.checkSession(c, actor); err != nil {
		report(c, err)
		return
	}
	id, err := recordID(c.Param("id"))
	if err != nil || id == 0 {
		report(c, errInput)
		return
	}
	var input noteRequest
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input.Note == nil || len(*input.Note) > 1024 || len(input.Version) != 64 {
		report(c, errInput)
		return
	}
	var after targetSummary
	ctx := c.Request.Context()
	err = s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		auth, err := s.authorize(ctx, tx, actor, time.Now(), true)
		if err != nil {
			return err
		}
		groups, err := auth.groups(ctx, tx, opNote, true)
		if err != nil {
			return err
		}
		after, err = applyTargetNote(tx, actor, id, input, groups)
		return err
	})
	if err != nil {
		report(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, after)
}

func applyTargetNote(tx *gorm.DB, actor Actor, id int64, input noteRequest, groups []int64) (targetSummary, error) {
	var row targetRow
	err := targets(tx, groups).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id, ident, note, update_at").Where("id = ?", id).Take(&row).Error
	if err != nil {
		return targetSummary{}, err
	}
	before := row.summary("web")
	if before.Version != input.Version {
		return targetSummary{}, errConflict
	}
	if err := models.MonitorGuardTargets(tx, []string{row.Ident}); err != nil {
		return targetSummary{}, errForbidden
	}
	now := time.Now().Unix()
	next := max(now, row.UpdateAt+1)
	subquery := tx.Model(&models.TargetBusiGroup{}).Select("target_ident").Where("group_id > 0 AND group_id IN ?", groups)
	result := tx.Model(&models.Target{}).Where("id = ? AND update_at = ? AND note = ? AND ident IN (?)", id, row.UpdateAt, row.Note, subquery).
		Updates(map[string]any{"note": *input.Note, "update_at": next})
	if result.Error != nil {
		return targetSummary{}, result.Error
	}
	if result.RowsAffected != 1 {
		return targetSummary{}, errConflict
	}
	row.Note, row.UpdateAt = *input.Note, next
	after := row.summary("web")
	after.CanEdit = true
	entry := models.SiteAccessAudit{PersonID: actor.PersonID, SiteID: actor.SiteID, TargetID: id, RequestID: actor.RequestID,
		Before: before.Version, After: after.Version, CreatedAt: now}
	if err := tx.Create(&entry).Error; err != nil {
		return targetSummary{}, err
	}
	return after, nil
}

func (s *Service) eligibility(c *gin.Context) {
	auth, err := s.requestAccess(c, "notify")
	if err != nil {
		report(c, err)
		return
	}
	var input struct {
		AlertID int64 `json:"alertId"`
	}
	decoder := json.NewDecoder(c.Request.Body)
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || input.AlertID <= 0 {
		report(c, errInput)
		return
	}
	ctx := c.Request.Context()
	groups, err := auth.groups(ctx, s.db, opAlerts, false)
	if err != nil && !errors.Is(err, errForbidden) {
		report(c, err)
		return
	}
	c.Header("Cache-Control", "no-store")
	var row alertSummary
	err = s.db.WithContext(ctx).Model(&models.AlertCurEvent{}).Select("id, rule_name, severity, group_id, trigger_time").
		Where("id = ? AND group_id > 0 AND group_id IN ?", input.AlertID, groups).Take(&row).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		c.JSON(http.StatusOK, gin.H{"eligible": false})
		return
	}
	if err != nil {
		report(c, err)
		return
	}
	row.RuleName = strings.TrimSpace(row.RuleName)
	c.JSON(http.StatusOK, gin.H{"eligible": true, "alert": row})
}
