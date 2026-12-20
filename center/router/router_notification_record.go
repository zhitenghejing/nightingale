package router

import (
	"net/http"
	"strings"

	"github.com/ccfos/nightingale/v6/alert/sender"
	"github.com/ccfos/nightingale/v6/alert/sender/provider"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/ginx"

	"github.com/gin-gonic/gin"
	"github.com/toolkits/pkg/logger"
)

type NotificationResponse struct {
	SubRules []SubRule           `json:"sub_rules"`
	Notifies map[string][]Record `json:"notifies"`
}

type SubRule struct {
	SubID        int64               `json:"sub_id"`
	NotifyRuleId int64               `json:"notify_rule_id"`
	Notifies     map[string][]Record `json:"notifies"`
}

type Record struct {
	NotifyRuleId int64  `json:"notify_rule_id"`
	Target       string `json:"target"`
	Username     string `json:"username"`
	Status       int    `json:"status"`
	Detail       string `json:"detail"`
}

// notificationRecordAdd
func (rt *Router) notificationRecordAdd(c *gin.Context) {
	var req []*models.NotificationRecord
	ginx.BindJSON(c, &req)
	err := sender.PushNotifyRecords(req)
	ginx.Dangerous(err, 429)

	ginx.NewRender(c).Data(nil, err)
}

func (rt *Router) notificationRecordList(c *gin.Context) {
	eid := ginx.UrlParamInt64(c, "eid")
	if managedWeb(c) || rt.Center.SiteAccess.Enable {
		current, err := models.AlertCurEventGetById(rt.Ctx, eid)
		ginx.Dangerous(err)
		if current != nil {
			rt.perm("/alert-cur-events")(c)
			rt.bgroCheck(c, current.GroupId)
		} else {
			history, err := models.AlertHisEventGetById(rt.Ctx, eid)
			ginx.Dangerous(err)
			if history == nil {
				ginx.Bomb(http.StatusNotFound, "No such alert event")
			}
			rt.perm("/alert-his-events")(c)
			rt.bgroCheck(c, history.GroupId)
		}
	}
	lst, err := models.NotificationRecordsGetByEventId(rt.Ctx, eid)
	ginx.Dangerous(err)

	response := buildNotificationResponse(rt.Ctx, lst)
	ginx.NewRender(c).Data(response, nil)
}

// notificationRecordUsed 回答「这套部署是否产生过通知记录（无论成败）」，供新手引导判定「发送测试告警」这一步是否完成。
// 只回布尔和时间戳，不回渠道、接收人或内容，避免把通知明细暴露给只有页面权限的用户。
func (rt *Router) notificationRecordUsed(c *gin.Context) {
	record, err := models.NotificationRecordLatest(rt.Ctx)
	ginx.Dangerous(err)

	var lastAt int64
	if record != nil {
		lastAt = record.CreatedAt
	}

	ginx.NewRender(c).Data(gin.H{
		"used":    record != nil,
		"last_at": lastAt,
	}, nil)
}

// A pending attempt and its final acknowledgement are separate audit entries.
// Reconcile only that pair before the usual worst-status aggregation. Database
// row order is unspecified, and a different rule may share the same target.
func completedPlatform20Retries(records []*models.NotificationRecord) func(*models.NotificationRecord) int {
	type delivery struct {
		event, sub, rule int64
		channel, target  string
	}
	key := func(n *models.NotificationRecord) delivery {
		return delivery{n.EventId, n.SubId, n.NotifyRuleID, n.Channel, n.Target}
	}
	delivered := make(map[delivery]bool)
	for _, n := range records {
		if n.Status == models.NotiStatusSuccess && n.Details == provider.Platform20Delivered {
			delivered[key(n)] = true
		}
	}
	return func(n *models.NotificationRecord) int {
		if n.Status == models.NotiStatusFailure && delivered[key(n)] && strings.HasSuffix(n.Details, provider.Platform20Queued) {
			return models.NotiStatusSuccess
		}
		return n.Status
	}
}

func buildNotificationResponse(ctx *ctx.Context, nl []*models.NotificationRecord) NotificationResponse {
	response := NotificationResponse{
		SubRules: []SubRule{},
		Notifies: make(map[string][]Record),
	}

	subRuleMap := make(map[int64]*SubRule)

	// Collect all group IDs
	groupIdSet := make(map[int64]struct{})

	// map[SubId]map[Channel]map[Target]index
	filter := make(map[int64]map[string]map[string]int)

	status := completedPlatform20Retries(nl)
	for i, n := range nl {
		// Keep the original attempt intact for any other readers.
		copy := *n
		copy.Status = status(n)
		n = &copy
		nl[i] = n
		// 对相同的 channel-target 进行合并
		for _, gid := range n.GetGroupIds(ctx) {
			groupIdSet[gid] = struct{}{}
		}

		if _, exists := filter[n.SubId]; !exists {
			filter[n.SubId] = make(map[string]map[string]int)
		}

		if _, exists := filter[n.SubId][n.Channel]; !exists {
			filter[n.SubId][n.Channel] = make(map[string]int)
		}

		idx, exists := filter[n.SubId][n.Channel][n.Target]
		if !exists {
			filter[n.SubId][n.Channel][n.Target] = i
		} else {
			if nl[idx].Status < n.Status {
				nl[idx].Status = n.Status
			}
			nl[idx].Details = nl[idx].Details + ", " + n.Details
			nl[i] = nil
		}

	}

	// Fill usernames only once
	usernameByTarget := fillUserNames(ctx, groupIdSet)

	for _, n := range nl {
		if n == nil {
			continue
		}

		m := usernameByTarget[n.Target]
		usernames := make([]string, 0, len(m))
		for k := range m {
			usernames = append(usernames, k)
		}

		// 通知目标原样展示，只遮像凭证的部分（机器人 token、回调地址里的密钥等）
		n.Target = provider.MaskNotifyTarget(n.Target)
		record := Record{
			Target:       n.Target,
			Status:       n.Status,
			Detail:       n.Details,
			NotifyRuleId: n.NotifyRuleID,
		}

		record.Username = strings.Join(usernames, ",")

		if n.SubId > 0 {
			// Handle SubRules
			subRule, ok := subRuleMap[n.SubId]
			if !ok {
				newSubRule := &SubRule{
					NotifyRuleId: n.NotifyRuleID,
					SubID:        n.SubId,
				}
				newSubRule.Notifies = make(map[string][]Record)
				newSubRule.Notifies[n.Channel] = []Record{record}

				subRuleMap[n.SubId] = newSubRule
			} else {
				if _, exists := subRule.Notifies[n.Channel]; !exists {

					subRule.Notifies[n.Channel] = []Record{record}
				} else {
					subRule.Notifies[n.Channel] = append(subRule.Notifies[n.Channel], record)
				}
			}
			continue
		}

		if response.Notifies == nil {
			response.Notifies = make(map[string][]Record)
		}

		if _, exists := response.Notifies[n.Channel]; !exists {
			response.Notifies[n.Channel] = []Record{record}
		} else {
			response.Notifies[n.Channel] = append(response.Notifies[n.Channel], record)
		}
	}

	for _, subRule := range subRuleMap {
		response.SubRules = append(response.SubRules, *subRule)
	}

	return response
}

func fillUserNames(ctx *ctx.Context, groupIdSet map[int64]struct{}) map[string]map[string]struct{} {
	userNameByTarget := make(map[string]map[string]struct{})

	gids := make([]int64, 0, len(groupIdSet))
	for gid := range groupIdSet {
		gids = append(gids, gid)
	}

	users, err := models.UsersGetByGroupIds(ctx, gids)
	if err != nil {
		logger.Errorf("UsersGetByGroupIds failed, err: %v", err)
		return userNameByTarget
	}

	for _, user := range users {
		logger.Warningf("user: %s", user.Username)
		for _, ch := range models.DefaultChannels {
			target, exist := user.ExtractToken(ch)
			if exist {
				if _, ok := userNameByTarget[target]; !ok {
					userNameByTarget[target] = make(map[string]struct{})
				}
				userNameByTarget[target][user.Username] = struct{}{}
			}
		}
	}

	return userNameByTarget
}
