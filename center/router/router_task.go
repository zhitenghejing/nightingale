package router

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/alert/sender"
	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/ginx"
	"github.com/ccfos/nightingale/v6/pkg/strx"

	imodels "github.com/flashcatcloud/ibex/src/models"
	"github.com/gin-gonic/gin"
)

// parseAuthLevels 解析逗号分隔的 auth_level 字符串，支持不传(返回空)和传多个
func parseAuthLevels(s string) []int {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}

	parts := strings.Split(s, ",")
	levels := make([]int, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if v, err := strconv.Atoi(p); err == nil {
			levels = append(levels, v)
		}
	}
	return levels
}

func (rt *Router) limitTaskFields(c *gin.Context, records []*models.TaskRecord) {
	allowScript := rt.canOperate(c, "/job-tasks/add")
	for _, rec := range records {
		rec.IbexAuthUser, rec.IbexAuthPass = "", ""
		if !allowScript {
			rec.Script, rec.Args, rec.IbexAddress = "", "", ""
		}
	}
}

func (rt *Router) taskGets(c *gin.Context) {
	bgid := ginx.UrlParamInt64(c, "id")
	mine := ginx.QueryBool(c, "mine", false)
	days := ginx.QueryInt64(c, "days", 7)
	limit := ginx.QueryInt(c, "limit", 20)
	query := ginx.QueryStr(c, "query", "")
	authLevels := parseAuthLevels(ginx.QueryStr(c, "auth_level", ""))
	user := c.MustGet("user").(*models.User)

	creator := ""
	if mine {
		creator = user.Username
	}

	beginTime := time.Now().Unix() - days*24*3600

	total, err := models.TaskRecordTotal(rt.Ctx, []int64{bgid}, beginTime, creator, query, authLevels)
	ginx.Dangerous(err)

	list, err := models.TaskRecordGets(rt.Ctx, []int64{bgid}, beginTime, creator, query, authLevels, limit, ginx.Offset(c, limit))
	ginx.Dangerous(err)

	rt.limitTaskFields(c, list)
	ginx.NewRender(c).Data(gin.H{
		"total": total,
		"list":  list,
	}, nil)
}

func (rt *Router) taskGetsByGids(c *gin.Context) {
	gids := strx.IdsInt64ForAPI(ginx.QueryStr(c, "gids", ""), ",")
	if managedWeb(c) {
		gids = rt.managedWebGroups(c, "/job-tasks", gids)
		if len(gids) == 0 {
			ginx.NewRender(c).Data([]int{}, nil)
			return
		}
	} else if len(gids) > 0 {
		for _, gid := range gids {
			rt.bgroCheck(c, gid)
		}
	} else {
		me := c.MustGet("user").(*models.User)
		if !me.IsAdmin() {
			var err error
			gids, err = models.MyBusiGroupIds(rt.Ctx, me.Id)
			ginx.Dangerous(err)

			if len(gids) == 0 {
				ginx.NewRender(c).Data([]int{}, nil)
				return
			}
		}
	}

	mine := ginx.QueryBool(c, "mine", false)
	days := ginx.QueryInt64(c, "days", 7)
	limit := ginx.QueryInt(c, "limit", 20)
	query := ginx.QueryStr(c, "query", "")
	authLevels := parseAuthLevels(ginx.QueryStr(c, "auth_level", ""))
	user := c.MustGet("user").(*models.User)

	creator := ""
	if mine {
		creator = user.Username
	}

	beginTime := time.Now().Unix() - days*24*3600

	total, err := models.TaskRecordTotal(rt.Ctx, gids, beginTime, creator, query, authLevels)
	ginx.Dangerous(err)

	list, err := models.TaskRecordGets(rt.Ctx, gids, beginTime, creator, query, authLevels, limit, ginx.Offset(c, limit))
	ginx.Dangerous(err)

	rt.limitTaskFields(c, list)
	ginx.NewRender(c).Data(gin.H{
		"total": total,
		"list":  list,
	}, nil)
}

const managedTaskPath = "/busi-group/:id/task/:id"

// The Ibex detail response includes the script, arguments and input. Return
// only the recorded display fields and live host statuses for read-only roles.
func (rt *Router) checkManagedTask(c *gin.Context) {
	if len(c.Params) < 2 || c.Params[0].Key != "id" || c.Params[1].Key != "id" {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	taskID, err := strconv.ParseInt(c.Params[1].Value, 10, 64)
	if err != nil || taskID <= 0 {
		ginx.Bomb(http.StatusBadRequest, "invalid task id")
	}
	record, err := models.TaskRecordGetById(rt.Ctx, taskID)
	ginx.Dangerous(err)
	if record == nil || record.GroupId <= 0 || record.GroupId != ginx.UrlParamInt64(c, "id") {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	write := c.Request.Method != http.MethodGet
	canExecute := rt.canOperate(c, "/job-tasks/add")
	if !canExecute && (write || c.FullPath() != "/api/n9e"+managedTaskPath) {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	if !write && canExecute {
		return
	}
	// Use the same host partition as the Ibex task handler. Never read stdout
	// or stderr while collecting the list for a viewer or checking an action.
	db := rt.Ctx.DB.WithContext(c.Request.Context())
	var hosts []imodels.TaskHost
	ginx.Dangerous(db.Table(fmt.Sprintf("task_host_%d", taskID%100)).Select("host", "status").
		Where("id = ?", taskID).Order("ii").Find(&hosts).Error)
	if write {
		names := make([]string, 0, len(hosts))
		for _, host := range hosts {
			names = append(names, host.Host)
		}
		if len(names) == 0 || c.Param("host") != "" && !slices.Contains(names, c.Param("host")) {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
		rt.checkTargetPerm(c, names)
		return
	}
	var action imodels.TaskAction
	ginx.Dangerous(db.Where("id = ?", taskID).Find(&action).Error)
	c.Abort()
	ginx.NewRender(c).Data(gin.H{
		"meta": gin.H{
			"id": taskID, "title": record.Title, "account": record.Account, "creator": record.CreateBy,
			"created": time.Unix(record.CreateAt, 0), "done": action.Id == 0, "timeout": record.Timeout,
			"batch": record.Batch, "tolerance": record.Tolerance, "pause": record.Pause,
		},
		"hosts": hosts, "action": action.Action, "group_id": record.GroupId,
	}, nil)
}

func (rt *Router) taskRecordAdd(c *gin.Context) {
	var f *models.TaskRecord
	ginx.BindJSON(c, &f)
	ginx.NewRender(c).Message(f.Add(rt.Ctx))
}

func (rt *Router) taskAdd(c *gin.Context) {
	var f models.TaskForm
	ginx.BindJSON(c, &f)

	if managedWeb(c) {
		hosts := make([]string, 0, len(f.Hosts))
		for _, host := range f.Hosts {
			hosts = append(hosts, strings.TrimSpace(host))
		}
		rt.checkTargetPerm(c, hosts)
	}
	taskId, err := TaskAdd(rt.Ctx, c, rt.Ibex.Enable, f)
	ginx.NewRender(c).Data(taskId, err)
}

func TaskAdd(ctx *ctx.Context, c *gin.Context, ibexEnable bool, f models.TaskForm) (int64, error) {
	if !ibexEnable {
		return 0, errors.New("This functionality has not been enabled. Please contact the system administrator to activate it.")
	}

	// 把 f.Hosts 中的空字符串过滤掉
	hosts := make([]string, 0, len(f.Hosts))
	for i := range f.Hosts {
		if strings.TrimSpace(f.Hosts[i]) != "" {
			hosts = append(hosts, strings.TrimSpace(f.Hosts[i]))
		}
	}
	f.Hosts = hosts

	bgid := ginx.UrlParamInt64(c, "id")
	user := c.MustGet("user").(*models.User)
	f.Creator = user.Username

	err := CheckTargetsExistByIndent(ctx, f.Hosts)
	if err != nil {
		return 0, err
	}

	err = f.Verify()
	if err != nil {
		return 0, err
	}

	f.HandleFH(f.Hosts[0])

	// check permission
	CheckTargetPerm(ctx, c, f.Hosts)

	// After validating the request, recheck the live assignment at dispatch.
	// Ibex cannot retract a job already accepted by the executor.
	if identity, ok := siteaccess.ManagedIdentity(c.Request.Context()); ok {
		current, err := identity.Refresh(c.Request.Context())
		if err != nil || !current.LocalWeb || current.UserID != user.Id || !slices.Contains(current.WriteGroups, bgid) {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
		operator, err := models.UserGetById(ctx, current.UserID)
		if err != nil || operator == nil || operator.IsAdmin() || operator.IsDisabled() {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
		allowed, err := operator.CheckPerm(ctx, "/job-tasks/add")
		if err != nil || !allowed {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
	}

	// call ibex
	taskId, err := sender.TaskAdd(f, user.Username, ctx.IsCenter)
	ginx.Dangerous(err)

	if taskId <= 0 {
		ginx.Dangerous("created task.id is zero")
	}

	// write db
	record := models.TaskRecord{
		Id:           taskId,
		GroupId:      bgid,
		Title:        f.Title,
		Account:      f.Account,
		Batch:        f.Batch,
		Tolerance:    f.Tolerance,
		Timeout:      f.Timeout,
		Pause:        f.Pause,
		Script:       f.Script,
		Args:         f.Args,
		SystemCaller: f.SystemCaller,
		AuthLevel:    f.AuthLevel,
		CreateAt:     time.Now().Unix(),
		CreateBy:     f.Creator,
	}

	err = record.Add(ctx)
	return taskId, err
}
