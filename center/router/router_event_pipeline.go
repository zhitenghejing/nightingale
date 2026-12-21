package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"time"

	"github.com/ccfos/nightingale/v6/alert/pipeline/engine"
	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/ccfos/nightingale/v6/pkg/ginx"

	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/toolkits/pkg/i18n"
	"github.com/toolkits/pkg/logger"
	"gorm.io/gorm"
)

func managedPipelineOwnerAllowed(identity siteaccess.NativeIdentity, pipeline *models.EventPipeline, write bool) bool {
	if pipeline.GroupId > 0 {
		groups := identity.Groups
		if write {
			groups = identity.WriteGroups
		}
		return slices.Contains(groups, pipeline.GroupId)
	}
	if write {
		return managedNotifyRuleOwnersAllowed(pipeline.TeamIds, identity.Teams)
	}
	for _, team := range pipeline.TeamIds {
		if slices.Contains(identity.Teams, team) {
			return true
		}
	}
	return false
}

func managedPipelineProcessorAllowed(typ string, config interface{}) bool {
	switch typ {
	case "relabel", "event_update", "event_drop", "logic.if", "logic.switch":
		return true
	case "ai_summary":
		// Engineers may use a locally configured model. Inline URLs could make
		// unreviewed requests from the Nightingale server's network.
		var configRef struct {
			ModelID int64 `json:"llm_config_id"`
		}
		payload, err := json.Marshal(config)
		return err == nil && json.Unmarshal(payload, &configRef) == nil && configRef.ModelID > 0
	default:
		return false
	}
}

func checkManagedPipelineProcessors(c *gin.Context, pipeline *models.EventPipeline) {
	if !managedWeb(c) {
		return
	}
	for _, processor := range pipeline.ProcessorConfigs {
		if !managedPipelineProcessorAllowed(processor.Typ, processor.Config) {
			ginx.Bomb(http.StatusForbidden, "workflow processor requires local administration")
		}
	}
	for _, node := range pipeline.Nodes {
		if !managedPipelineProcessorAllowed(node.Type, node.Config) {
			ginx.Bomb(http.StatusForbidden, "workflow processor requires local administration")
		}
	}
}

func (rt *Router) managedPipelineACL(c *gin.Context, pipelineID int64) *models.EventPipeline {
	pipeline, err := models.GetEventPipeline(rt.Ctx, pipelineID)
	if err != nil {
		ginx.Bomb(http.StatusNotFound, "pipeline not found")
	}
	rt.checkEventPipelinePermission(c, pipeline)
	return pipeline
}

func (rt *Router) scopedPipelineExecutionContext(c *gin.Context, pipelineID int64) *ctx.Context {
	identity, managed := siteaccess.ManagedIdentity(c.Request.Context())
	if !managed || !identity.LocalWeb {
		return rt.Ctx
	}
	db := models.DB(rt.Ctx).WithContext(c.Request.Context())
	var allowedIDs []int64
	if pipelineID > 0 {
		rt.managedPipelineACL(c, pipelineID)
		allowedIDs = []int64{pipelineID}
	} else {
		var pipelines []*models.EventPipeline
		err := db.Select("id", "group_id", "team_ids").Find(&pipelines).Error
		ginx.Dangerous(err)
		for _, pipeline := range pipelines {
			if managedPipelineOwnerAllowed(identity, pipeline, false) {
				allowedIDs = append(allowedIDs, pipeline.ID)
			}
		}
	}
	return ctx.NewContext(c.Request.Context(), managedPipelineExecutions(db, allowedIDs, identity.Groups), true)
}

func managedPipelineExecutions(db *gorm.DB, pipelineIDs, eventGroups []int64) *gorm.DB {
	current := db.Model(&models.AlertCurEvent{}).Select("id").Where("group_id IN ?", eventGroups)
	history := db.Model(&models.AlertHisEvent{}).Select("id").Where("group_id IN ?", eventGroups)
	return db.Where("pipeline_id IN ?", pipelineIDs).
		Where("(event_id = 0 OR event_id IN (?) OR event_id IN (?))", current, history).
		Session(&gorm.Session{})
}

// checkEventPipelinePermission 根据 pipeline 的 group_id 决定鉴权方式
// group_id > 0: 使用业务组鉴权; group_id = 0: 使用 teamids 鉴权
func (rt *Router) checkEventPipelinePermission(c *gin.Context, pipeline *models.EventPipeline, permFlag ...string) {
	write := len(permFlag) > 0 && permFlag[0] == "rw"
	if identity, ok := siteaccess.ManagedIdentity(c.Request.Context()); ok && identity.LocalWeb {
		if !managedPipelineOwnerAllowed(identity, pipeline, write) {
			ginx.Bomb(http.StatusForbidden, "forbidden")
		}
		return
	}
	me := c.MustGet("user").(*models.User)
	if pipeline.GroupId > 0 {
		if write {
			rt.bgrwCheck(c, pipeline.GroupId)
		} else {
			rt.bgroCheck(c, pipeline.GroupId)
		}
	} else {
		ginx.Dangerous(me.CheckGroupPermission(rt.Ctx, pipeline.TeamIds))
	}
}

// 获取事件Pipeline列表
// Workflow nodes can contain inline HTTP headers, input defaults and scripts.
func (rt *Router) limitPipelineFields(c *gin.Context, pipelines ...*models.EventPipeline) {
	if rt.canOperate(c, "/event-pipelines/put") {
		return
	}
	for _, p := range pipelines {
		p.ProcessorConfigs = nil
		p.Nodes = nil
		p.Inputs = nil
		p.Connections = nil
	}
}

func (rt *Router) eventPipelinesList(c *gin.Context) {
	me := c.MustGet("user").(*models.User)
	groupId := ginx.QueryInt64(c, "group_id", -1)
	useCase := ginx.QueryStr(c, "use_case", "")

	// 不传 group_id 默认查 group_id=0 的
	if groupId < 0 {
		groupId = 0
	}

	pipelines, err := models.ListEventPipelinesByUseCase(rt.Ctx, groupId, useCase)
	ginx.Dangerous(err)

	identity, managed := siteaccess.ManagedIdentity(c.Request.Context())
	if managed && identity.LocalWeb {
		pipelines = slices.DeleteFunc(pipelines, func(pipeline *models.EventPipeline) bool {
			return !managedPipelineOwnerAllowed(identity, pipeline, false)
		})
	}

	allTids := make([]int64, 0)
	for _, pipeline := range pipelines {
		allTids = append(allTids, pipeline.TeamIds...)
	}
	ugMap, err := models.UserGroupIdAndNameMap(rt.Ctx, allTids)
	ginx.Dangerous(err)
	for _, pipeline := range pipelines {
		for _, tid := range pipeline.TeamIds {
			pipeline.TeamNames = append(pipeline.TeamNames, ugMap[tid])
		}
		// 兼容处理：自动填充工作流字段
		pipeline.FillWorkflowFields()
	}
	models.FillUpdateByNicknames(rt.Ctx, pipelines)
	rt.limitPipelineFields(c, pipelines...)

	// 统一填充默认值
	for _, pipeline := range pipelines {
		if pipeline.TriggerMode == "" {
			pipeline.TriggerMode = models.TriggerModeEvent
		}
		if pipeline.UseCase == "" {
			pipeline.UseCase = models.UseCaseEventPipeline
		}
	}

	if managed && identity.LocalWeb {
		ginx.NewRender(c).Data(pipelines, nil)
		return
	}

	// 业务组场景：使用业务组鉴权，admin 或有权限的用户可见
	if groupId > 0 {
		if !me.IsAdmin() {
			bg := BusiGroup(rt.Ctx, groupId)
			can, err := me.CanDoBusiGroup(rt.Ctx, bg)
			ginx.Dangerous(err)
			if !can {
				ginx.NewRender(c).Data(make([]*models.EventPipeline, 0), nil)
				return
			}
		}
		ginx.NewRender(c).Data(pipelines, nil)
		return
	}

	// 工作流页面场景 (group_id=0)：使用 teamids 鉴权
	if me.IsAdmin() {
		ginx.NewRender(c).Data(pipelines, nil)
		return
	}

	gids, err := models.MyGroupIdsMap(rt.Ctx, me.Id)
	ginx.Dangerous(err)

	res := make([]*models.EventPipeline, 0)
	for _, pipeline := range pipelines {
		for _, tid := range pipeline.TeamIds {
			if _, ok := gids[tid]; ok {
				res = append(res, pipeline)
				break
			}
		}
	}

	ginx.NewRender(c).Data(res, nil)
}

// 获取单个事件Pipeline详情
func (rt *Router) getEventPipeline(c *gin.Context) {
	id := ginx.UrlParamInt64(c, "id")
	pipeline, err := models.GetEventPipeline(rt.Ctx, id)
	ginx.Dangerous(err)
	rt.checkEventPipelinePermission(c, pipeline)

	err = pipeline.FillTeamNames(rt.Ctx)
	ginx.Dangerous(err)

	// 兼容处理：自动填充工作流字段
	pipeline.FillWorkflowFields()
	if pipeline.TriggerMode == "" {
		pipeline.TriggerMode = models.TriggerModeEvent
	}
	if pipeline.UseCase == "" {
		pipeline.UseCase = models.UseCaseEventPipeline
	}

	rt.limitPipelineFields(c, pipeline)
	ginx.NewRender(c).Data(pipeline, nil)
}

// 创建事件Pipeline
func (rt *Router) addEventPipeline(c *gin.Context) {
	var pipeline models.EventPipeline
	ginx.BindJSON(c, &pipeline)

	user := c.MustGet("user").(*models.User)
	now := time.Now().Unix()
	pipeline.CreateBy = user.Username
	pipeline.CreateAt = now
	pipeline.UpdateAt = now
	pipeline.UpdateBy = user.Username

	err := pipeline.Verify()
	if err != nil {
		bombErr(http.StatusBadRequest, err)
	}

	rt.checkEventPipelinePermission(c, &pipeline, "rw")
	checkManagedPipelineProcessors(c, &pipeline)
	err = models.CreateEventPipeline(rt.Ctx, &pipeline)
	ginx.NewRender(c).Data(pipeline.ID, err)
}

// 更新事件Pipeline
func (rt *Router) updateEventPipeline(c *gin.Context) {
	var f models.EventPipeline
	ginx.BindJSON(c, &f)

	me := c.MustGet("user").(*models.User)
	f.UpdateBy = me.Username
	f.UpdateAt = time.Now().Unix()

	pipeline, err := models.GetEventPipeline(rt.Ctx, f.ID)
	if err != nil {
		ginx.Bomb(http.StatusNotFound, "No such event pipeline")
	}
	rt.checkEventPipelinePermission(c, pipeline, "rw")

	if managedWeb(c) || f.GroupId != pipeline.GroupId {
		rt.checkEventPipelinePermission(c, &f, "rw")
	}
	checkManagedPipelineProcessors(c, &f)

	ginx.NewRender(c).Message(pipeline.Update(rt.Ctx, &f))
}

// 删除事件Pipeline
func (rt *Router) deleteEventPipelines(c *gin.Context) {
	var f struct {
		Ids []int64 `json:"ids"`
	}
	ginx.BindJSON(c, &f)

	if len(f.Ids) == 0 {
		ginx.Bomb(http.StatusBadRequest, "ids required")
	}

	for _, id := range f.Ids {
		pipeline, err := models.GetEventPipeline(rt.Ctx, id)
		ginx.Dangerous(err)
		rt.checkEventPipelinePermission(c, pipeline, "rw")
	}

	err := models.DeleteEventPipelines(rt.Ctx, f.Ids)
	ginx.NewRender(c).Message(err)
}

// 批量启用/停用事件Pipeline
// 相比 PUT /event-pipeline 的整条覆盖，这里只接受 ids + disabled，调用方无需回传整条记录，
// 因此不会用陈旧快照覆盖掉别人并发修改的 processors / 过滤条件。
func (rt *Router) updateEventPipelinesDisabled(c *gin.Context) {
	var f struct {
		Ids      []int64 `json:"ids"`
		Disabled bool    `json:"disabled"`
	}
	ginx.BindJSON(c, &f)

	if len(f.Ids) == 0 {
		ginx.Bomb(http.StatusBadRequest, "ids required")
	}

	for _, id := range f.Ids {
		pipeline, err := models.GetEventPipeline(rt.Ctx, id)
		ginx.Dangerous(err)
		rt.checkEventPipelinePermission(c, pipeline, "rw")
	}

	me := c.MustGet("user").(*models.User)
	ginx.NewRender(c).Message(models.UpdateEventPipelinesDisabled(rt.Ctx, f.Ids, f.Disabled, me.Username))
}

// MockEventForm 是两个试跑接口共用的「模拟事件」入参。
// 与通知规则测试（NotifyTestForm.UseMockEvent）保持同一套语义：新环境没有历史事件时
// 也能验证配置。差别在于工作流的处理器会「读事件内容」来决策（event_drop 判断
// Severity / IsRecovered / 标签，relabel 改标签），固定不变的样例只能覆盖一个分支，
// 所以额外允许前端指定级别与恢复态。
type MockEventForm struct {
	UseMockEvent    bool `json:"use_mock_event"`
	MockSeverity    int  `json:"mock_severity"`     // 1/2/3/4，缺省或非法时按 2 处理
	MockIsRecovered bool `json:"mock_is_recovered"` // 缺省为告警事件
}

// buildPipelineTestMockEvent 构造用于工作流试跑的内置模拟事件，不落库。
// 与通知规则测试共用 newMockEvent 的骨架，只在标签上做区分：工作流的处理器直接读标签
// 做判断（relabel 改写、event_drop 用 $event.TagsMap 分支），所以这里刻意多带上
// env / service / __name__，让用户抄文档里的示例片段就能直接跑出结果。
func buildPipelineTestMockEvent(lang string, f MockEventForm) *models.AlertCurEvent {
	return newMockEvent(mockEventSpec{
		RuleName:     i18n.Sprintf(lang, "Event pipeline test mock event"),
		RuleNote:     i18n.Sprintf(lang, "This is a mock event used by event pipeline tryrun, it is not persisted"),
		Hash:         "event-pipeline-test-mock-event",
		Severity:     f.MockSeverity,
		IsRecovered:  f.MockIsRecovered,
		PromQL:       "cpu_usage_idle < 10",
		TriggerValue: "6.70",
		ExtraTags:    []string{"__name__=cpu_usage_idle", "ident=mock-host-01", "env=prod", "service=web"},
	})
}

// resolveTryRunEvent 统一「用模拟事件」与「用历史事件」两条取事件的路径
func (rt *Router) resolveTryRunEvent(c *gin.Context, eventID int64, mock MockEventForm) *models.AlertCurEvent {
	if mock.UseMockEvent {
		return buildPipelineTestMockEvent(c.GetHeader("X-Language"), mock)
	}

	hisEvent, err := models.AlertHisEventGetById(rt.Ctx, eventID)
	if err != nil || hisEvent == nil {
		ginx.Bomb(http.StatusBadRequest, "event not found")
	}
	if managedWeb(c) {
		rt.bgroCheck(c, hisEvent.GroupId)
	}
	return hisEvent.ToCur()
}

// 测试事件Pipeline
func (rt *Router) tryRunEventPipeline(c *gin.Context) {
	var f struct {
		MockEventForm
		EventId        int64                `json:"event_id"`
		PipelineConfig models.EventPipeline `json:"pipeline_config"`
		InputVariables map[string]string    `json:"input_variables,omitempty"`
	}

	ginx.BindJSON(c, &f)

	event := rt.resolveTryRunEvent(c, f.EventId, f.MockEventForm)
	if managedWeb(c) && f.PipelineConfig.ID > 0 {
		pipeline := rt.managedPipelineACL(c, f.PipelineConfig.ID)
		rt.checkEventPipelinePermission(c, pipeline, "rw")
	}
	checkManagedPipelineProcessors(c, &f.PipelineConfig)

	lang := c.GetHeader("X-Language")
	me := c.MustGet("user").(*models.User)

	// 统一使用工作流引擎执行（兼容线性模式和工作流模式）
	workflowEngine := engine.NewWorkflowEngine(rt.Ctx)

	triggerCtx := &models.WorkflowTriggerContext{
		Mode:            models.TriggerModeAPI,
		TriggerBy:       me.Username,
		InputsOverrides: f.InputVariables,
	}

	resultEvent, result, err := workflowEngine.Execute(&f.PipelineConfig, event, triggerCtx)
	if err != nil {
		ginx.Bomb(http.StatusBadRequest, "pipeline execute error: %v", err)
	}

	m := map[string]interface{}{
		"event":        resultEvent,
		"result":       translateText(lang, result.Message),
		"status":       result.Status,
		"node_results": result.NodeResults,
	}

	if resultEvent == nil {
		m["result"] = i18n.Sprintf(lang, "event is dropped")
	}

	ginx.NewRender(c).Data(m, nil)
}

// 测试事件处理器
func (rt *Router) tryRunEventProcessor(c *gin.Context) {
	var f struct {
		MockEventForm
		EventId         int64                  `json:"event_id"`
		ProcessorConfig models.ProcessorConfig `json:"processor_config"`
	}
	ginx.BindJSON(c, &f)

	event := rt.resolveTryRunEvent(c, f.EventId, f.MockEventForm)

	if managedWeb(c) && !managedPipelineProcessorAllowed(f.ProcessorConfig.Typ, f.ProcessorConfig.Config) {
		ginx.Bomb(http.StatusForbidden, "workflow processor requires local administration")
	}
	processor, err := models.GetProcessorByType(f.ProcessorConfig.Typ, f.ProcessorConfig.Config)
	if err != nil {
		ginx.Bomb(200, "get processor err: %+v", err)
	}
	wfCtx := &models.WorkflowContext{
		Event: event,
		Vars:  make(map[string]interface{}),
	}
	wfCtx, res, err := processor.Process(rt.Ctx, wfCtx)
	if err != nil {
		ginx.Bomb(200, "processor err: %+v", err)
	}

	lang := c.GetHeader("X-Language")
	var resultEvent *models.AlertCurEvent
	if wfCtx != nil {
		resultEvent = wfCtx.Event
	}
	ginx.NewRender(c).Data(map[string]interface{}{
		"event":  resultEvent,
		"result": translateText(lang, res),
	}, nil)
}

func (rt *Router) tryRunEventProcessorByNotifyRule(c *gin.Context) {
	var f struct {
		EventId         int64                   `json:"event_id"`
		PipelineConfigs []models.PipelineConfig `json:"pipeline_configs"`
	}
	ginx.BindJSON(c, &f)

	event := rt.resolveTryRunEvent(c, f.EventId, MockEventForm{})

	pids := make([]int64, 0)
	for _, pc := range f.PipelineConfigs {
		if pc.Enable {
			pids = append(pids, pc.PipelineId)
		}
	}

	pipelines, err := models.GetEventPipelinesByIds(rt.Ctx, pids)
	if err != nil {
		ginx.Bomb(http.StatusBadRequest, "processors not found")
	}

	if managedWeb(c) {
		for _, pipeline := range pipelines {
			rt.checkEventPipelinePermission(c, pipeline, "rw")
			checkManagedPipelineProcessors(c, pipeline)
		}
	}
	wfCtx := &models.WorkflowContext{
		Event: event,
		Vars:  make(map[string]interface{}),
	}
	for _, pl := range pipelines {
		for _, p := range pl.ProcessorConfigs {
			processor, err := models.GetProcessorByType(p.Typ, p.Config)
			if err != nil {
				ginx.Bomb(http.StatusBadRequest, "get processor: %+v err: %+v", p, err)
			}

			wfCtx, _, err = processor.Process(rt.Ctx, wfCtx)
			if err != nil {
				ginx.Bomb(http.StatusBadRequest, "processor: %+v err: %+v", p, err)
			}
			if wfCtx == nil || wfCtx.Event == nil {
				lang := c.GetHeader("X-Language")
				ginx.NewRender(c).Data(map[string]interface{}{
					"event":  nil,
					"result": i18n.Sprintf(lang, "event is dropped"),
				}, nil)
				return
			}
		}
	}

	ginx.NewRender(c).Data(wfCtx.Event, nil)
}

func (rt *Router) eventPipelinesListByService(c *gin.Context) {
	pipelines, err := models.ListEventPipelines(rt.Ctx)
	ginx.NewRender(c).Data(pipelines, err)
}

type EventPipelineRequest struct {
	// 事件数据（可选，如果不传则使用空事件）
	Event *models.AlertCurEvent `json:"event,omitempty"`
	// 输入参数覆盖
	InputsOverrides map[string]string `json:"inputs_overrides,omitempty"`

	Username string `json:"username,omitempty"`
}

// executePipelineTrigger 执行 Pipeline 触发的公共逻辑
func (rt *Router) executePipelineTrigger(pipeline *models.EventPipeline, req *EventPipelineRequest, triggerBy string, authorize func() bool) (string, error) {
	// 准备事件数据
	var event *models.AlertCurEvent
	if req.Event != nil {
		event = req.Event
	} else {
		// 创建空事件
		event = &models.AlertCurEvent{
			TriggerTime: time.Now().Unix(),
		}
	}

	// 生成执行ID
	executionID := uuid.New().String()

	// 创建触发上下文
	triggerCtx := &models.WorkflowTriggerContext{
		Mode:            models.TriggerModeAPI,
		TriggerBy:       triggerBy,
		InputsOverrides: req.InputsOverrides,
		RequestID:       executionID,
	}

	// 异步执行工作流
	go func() {
		if authorize != nil && !authorize() {
			return
		}
		workflowEngine := engine.NewWorkflowEngine(rt.Ctx)
		_, _, err := workflowEngine.Execute(pipeline, event, triggerCtx)
		if err != nil {
			logger.Errorf("async workflow execute error: pipeline_id=%d execution_id=%s err=%v",
				pipeline.ID, executionID, err)
		}
	}()

	return executionID, nil
}

// triggerEventPipelineByService Service 调用触发工作流执行
func (rt *Router) triggerEventPipelineByService(c *gin.Context) {
	pipelineID := ginx.UrlParamInt64(c, "id")
	var f EventPipelineRequest
	ginx.BindJSON(c, &f)

	// 获取 Pipeline
	pipeline, err := models.GetEventPipeline(rt.Ctx, pipelineID)
	if err != nil {
		ginx.Bomb(http.StatusNotFound, "pipeline not found: %v", err)
	}

	executionID, err := rt.executePipelineTrigger(pipeline, &f, f.Username, nil)
	if err != nil {
		ginx.Bomb(http.StatusBadRequest, "%v", err)
	}

	ginx.NewRender(c).Data(gin.H{
		"execution_id": executionID,
		"message":      "workflow execution started",
	}, nil)
}

func (rt *Router) managedPipelineRequestEvent(c *gin.Context, event *models.AlertCurEvent) *models.AlertCurEvent {
	if event == nil {
		return nil
	}
	if event.Id > 0 {
		return rt.resolveTryRunEvent(c, event.Id, MockEventForm{})
	}
	if event.GroupId > 0 {
		rt.bgroCheck(c, event.GroupId)
	}
	return event
}

// triggerEventPipelineByAPI API 触发工作流执行
func (rt *Router) triggerEventPipelineByAPI(c *gin.Context) {
	pipelineID := ginx.UrlParamInt64(c, "id")
	var f EventPipelineRequest
	ginx.BindJSON(c, &f)

	// 获取 Pipeline
	pipeline, err := models.GetEventPipeline(rt.Ctx, pipelineID)
	if err != nil {
		ginx.Bomb(http.StatusNotFound, "pipeline not found: %v", err)
	}

	// 检查权限
	rt.checkEventPipelinePermission(c, pipeline)
	me := c.MustGet("user").(*models.User)
	var authorize func() bool
	if identity, ok := siteaccess.ManagedIdentity(c.Request.Context()); ok && identity.LocalWeb {
		rt.checkEventPipelinePermission(c, pipeline, "rw")
		checkManagedPipelineProcessors(c, pipeline)
		f.Event = rt.managedPipelineRequestEvent(c, f.Event)
		requestContext := context.WithoutCancel(c.Request.Context())
		authorize = func() bool {
			check, cancel := context.WithTimeout(requestContext, 5*time.Second)
			defer cancel()
			current, err := identity.Refresh(check)
			if err != nil || !managedPipelineOwnerAllowed(current, pipeline, true) {
				return false
			}
			if f.Event != nil && f.Event.GroupId > 0 && !slices.Contains(current.Groups, f.Event.GroupId) {
				return false
			}
			currentCtx := ctx.NewContext(check, models.DB(rt.Ctx).WithContext(check), true)
			currentPipeline, err := models.GetEventPipeline(currentCtx, pipeline.ID)
			if err != nil || currentPipeline.UpdateAt != pipeline.UpdateAt ||
				!managedPipelineOwnerAllowed(current, currentPipeline, true) {
				return false
			}
			user, err := models.UserGetById(currentCtx, current.UserID)
			if err != nil || user == nil || user.IsDisabled() || user.IsAdmin() {
				return false
			}
			execute, err := user.CheckPerm(currentCtx, "/event-pipelines/execute")
			return err == nil && execute
		}
	}

	executionID, err := rt.executePipelineTrigger(pipeline, &f, me.Username, authorize)
	if err != nil {
		bombErr(http.StatusBadRequest, err)
	}

	ginx.NewRender(c).Data(gin.H{
		"execution_id": executionID,
		"message":      "workflow execution started",
	}, nil)
}

func (rt *Router) listAllEventPipelineExecutions(c *gin.Context) {
	pipelineId := ginx.QueryInt64(c, "pipeline_id", 0)
	pipelineName := ginx.QueryStr(c, "pipeline_name", "")
	mode := ginx.QueryStr(c, "mode", "")
	status := ginx.QueryStr(c, "status", "")
	// 与其它列表页一致的时间区间参数（秒级 unix 时间戳），0 表示该侧不限
	stime := ginx.QueryInt64(c, "stime", 0)
	etime := ginx.QueryInt64(c, "etime", 0)
	limit := ginx.QueryInt(c, "limit", 20)
	offset := ginx.QueryInt(c, "p", 1)

	if limit <= 0 || limit > 1000 {
		limit = 20
	}
	if offset <= 0 {
		offset = 1
	}

	executions, total, err := models.ListAllEventPipelineExecutions(rt.scopedPipelineExecutionContext(c, pipelineId), pipelineId, pipelineName, mode, status, stime, etime, limit, (offset-1)*limit)
	ginx.Dangerous(err)

	ginx.NewRender(c).Data(gin.H{
		"list":  executions,
		"total": total,
	}, nil)
}

func (rt *Router) listEventPipelineExecutions(c *gin.Context) {
	pipelineID := ginx.UrlParamInt64(c, "id")
	mode := ginx.QueryStr(c, "mode", "")
	status := ginx.QueryStr(c, "status", "")
	limit := ginx.QueryInt(c, "limit", 20)
	offset := ginx.QueryInt(c, "p", 1)

	if limit <= 0 || limit > 1000 {
		limit = 20
	}
	if offset <= 0 {
		offset = 1
	}

	executions, total, err := models.ListEventPipelineExecutions(rt.scopedPipelineExecutionContext(c, pipelineID), pipelineID, mode, status, limit, (offset-1)*limit)
	ginx.Dangerous(err)

	ginx.NewRender(c).Data(gin.H{
		"list":  executions,
		"total": total,
	}, nil)
}

func (rt *Router) getEventPipelineExecution(c *gin.Context) {
	execID := ginx.UrlParamStr(c, "exec_id")

	detail, err := models.GetEventPipelineExecutionDetail(rt.scopedPipelineExecutionContext(c, 0), execID)
	if err != nil {
		ginx.Bomb(http.StatusNotFound, "execution not found: %v", err)
	}
	if managedWeb(c) && detail.ID == "" {
		ginx.Bomb(http.StatusNotFound, "execution not found")
	}

	ginx.NewRender(c).Data(detail, nil)
}

func (rt *Router) getEventPipelineExecutionStats(c *gin.Context) {
	pipelineID := ginx.UrlParamInt64(c, "id")

	stats, err := models.GetEventPipelineExecutionStatistics(rt.scopedPipelineExecutionContext(c, pipelineID), pipelineID)
	ginx.Dangerous(err)

	ginx.NewRender(c).Data(stats, nil)
}

func (rt *Router) cleanEventPipelineExecutions(c *gin.Context) {
	var f struct {
		BeforeDays int `json:"before_days"`
	}
	ginx.BindJSON(c, &f)

	if f.BeforeDays <= 0 {
		f.BeforeDays = 30
	}

	beforeTime := time.Now().AddDate(0, 0, -f.BeforeDays).Unix()
	affected, err := models.DeleteEventPipelineExecutions(rt.Ctx, beforeTime)
	ginx.Dangerous(err)

	ginx.NewRender(c).Data(gin.H{
		"deleted": affected,
	}, nil)
}

func (rt *Router) streamEventPipeline(c *gin.Context) {
	pipelineID := ginx.UrlParamInt64(c, "id")

	var f EventPipelineRequest
	ginx.BindJSON(c, &f)

	pipeline, err := models.GetEventPipeline(rt.Ctx, pipelineID)
	if err != nil {
		ginx.Bomb(http.StatusNotFound, "pipeline not found: %v", err)
	}

	rt.checkEventPipelinePermission(c, pipeline)
	me := c.MustGet("user").(*models.User)
	if managedWeb(c) {
		rt.checkEventPipelinePermission(c, pipeline, "rw")
		checkManagedPipelineProcessors(c, pipeline)
		f.Event = rt.managedPipelineRequestEvent(c, f.Event)
	}

	var event *models.AlertCurEvent
	if f.Event != nil {
		event = f.Event
	} else {
		event = &models.AlertCurEvent{
			TriggerTime: time.Now().Unix(),
		}
	}

	triggerCtx := &models.WorkflowTriggerContext{
		Mode:            models.TriggerModeAPI,
		TriggerBy:       me.Username,
		InputsOverrides: f.InputsOverrides,
		RequestID:       uuid.New().String(),
		Stream:          true, // 流式端点强制启用流式输出
	}

	workflowEngine := engine.NewWorkflowEngine(rt.Ctx)
	_, result, err := workflowEngine.Execute(pipeline, event, triggerCtx)
	if err != nil {
		ginx.Bomb(http.StatusInternalServerError, "execute failed: %v", err)
	}

	if result.Stream && result.StreamChan != nil {
		rt.handleStreamResponse(c, result, triggerCtx.RequestID)
		return
	}

	ginx.NewRender(c).Data(result, nil)
}

func (rt *Router) handleStreamResponse(c *gin.Context, result *models.WorkflowResult, requestID string) {
	// 设置 SSE 响应头
	c.Header("Content-Type", "text/event-stream")
	c.Header("Cache-Control", "no-cache")
	c.Header("Connection", "keep-alive")
	c.Header("X-Accel-Buffering", "no") // 禁用 nginx 缓冲
	c.Header("X-Request-ID", requestID)

	flusher, ok := c.Writer.(http.Flusher)
	if !ok {
		ginx.Bomb(http.StatusInternalServerError, "streaming not supported")
		return
	}

	// 发送初始连接成功消息
	initData := fmt.Sprintf(`{"type":"connected","request_id":"%s","timestamp":%d}`, requestID, time.Now().UnixMilli())
	fmt.Fprintf(c.Writer, "data: %s\n\n", initData)
	flusher.Flush()

	// 从 channel 读取并发送 SSE
	timeout := time.After(30 * time.Minute) // 最长流式输出时间
	for {
		select {
		case chunk, ok := <-result.StreamChan:
			if !ok {
				// channel 关闭，发送结束标记
				return
			}

			data, err := json.Marshal(chunk)
			if err != nil {
				logger.Errorf("stream: failed to marshal chunk: %v", err)
				continue
			}

			fmt.Fprintf(c.Writer, "data: %s\n\n", data)
			flusher.Flush()

			if chunk.Done {
				return
			}

		case <-c.Request.Context().Done():
			// 客户端断开连接
			logger.Infof("stream: client disconnected, request_id=%s", requestID)
			return
		case <-timeout:
			logger.Errorf("stream: timeout, request_id=%s", requestID)
			return
		}
	}
}

func (rt *Router) streamEventPipelineByService(c *gin.Context) {
	pipelineID := ginx.UrlParamInt64(c, "id")

	var f EventPipelineRequest
	ginx.BindJSON(c, &f)

	pipeline, err := models.GetEventPipeline(rt.Ctx, pipelineID)
	if err != nil {
		ginx.Bomb(http.StatusNotFound, "pipeline not found: %v", err)
	}

	var event *models.AlertCurEvent
	if f.Event != nil {
		event = f.Event
	} else {
		event = &models.AlertCurEvent{
			TriggerTime: time.Now().Unix(),
		}
	}

	triggerCtx := &models.WorkflowTriggerContext{
		Mode:            models.TriggerModeAPI,
		TriggerBy:       f.Username,
		InputsOverrides: f.InputsOverrides,
		RequestID:       uuid.New().String(),
		Stream:          true, // 流式端点强制启用流式输出
	}

	workflowEngine := engine.NewWorkflowEngine(rt.Ctx)
	_, result, err := workflowEngine.Execute(pipeline, event, triggerCtx)
	if err != nil {
		ginx.Bomb(http.StatusInternalServerError, "execute failed: %v", err)
	}

	// 检查是否是流式输出
	if result.Stream && result.StreamChan != nil {
		rt.handleStreamResponse(c, result, triggerCtx.RequestID)
		return
	}

	ginx.NewRender(c).Data(result, nil)
}

// eventPipelineExecutionAdd 接收 edge 节点同步的 Pipeline 执行记录
func (rt *Router) eventPipelineExecutionAdd(c *gin.Context) {
	var execution models.EventPipelineExecution
	ginx.BindJSON(c, &execution)

	if execution.ID == "" {
		ginx.Bomb(http.StatusBadRequest, "id is required")
	}
	if execution.PipelineID <= 0 {
		ginx.Bomb(http.StatusBadRequest, "pipeline_id is required")
	}

	ginx.NewRender(c).Message(models.DB(rt.Ctx).Create(&execution).Error)
}
