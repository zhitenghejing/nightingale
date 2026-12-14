package router

import (
	"context"
	"testing"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestManagedPipelineOwnerUsesLocalReadWriteAndTeams(t *testing.T) {
	identity := siteaccess.NativeIdentity{Groups: []int64{1, 2}, WriteGroups: []int64{1}, Teams: []int64{4}}
	require.True(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{GroupId: 1}, true))
	require.True(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{GroupId: 2}, false))
	require.False(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{GroupId: 2}, true))
	require.False(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{GroupId: 3, TeamIds: []int64{4}}, false))
	require.True(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{TeamIds: []int64{4}}, true))
	require.True(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{TeamIds: []int64{4, 7}}, false))
	require.False(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{TeamIds: []int64{4, 7}}, true))
	require.False(t, managedPipelineOwnerAllowed(identity, &models.EventPipeline{}, false))
}

func TestManagedPipelineExecutionQueriesRequireOwnerAndEventVisibility(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&models.EventPipelineExecution{}, &models.AlertHisEvent{}, &models.AlertCurEvent{}))
	require.NoError(t, db.Create(&models.AlertCurEvent{Id: 1, GroupId: 1}).Error)
	require.NoError(t, db.Create(&models.AlertHisEvent{Id: 2, GroupId: 2}).Error)
	require.NoError(t, db.Create(&[]models.EventPipelineExecution{
		{ID: "allowed-event", PipelineID: 5, EventID: 1},
		{ID: "allowed-mock", PipelineID: 5},
		{ID: "denied-event", PipelineID: 5, EventID: 2},
		{ID: "unknown-event", PipelineID: 5, EventID: 3},
		{ID: "denied-pipeline", PipelineID: 6, EventID: 1},
	}).Error)
	queryCtx := ctx.NewContext(context.Background(), managedPipelineExecutions(db, []int64{5}, []int64{1}), true)
	records, total, err := models.ListAllEventPipelineExecutions(queryCtx, 0, "", "", "", 0, 0, 20, 0)
	require.NoError(t, err)
	require.EqualValues(t, 2, total)
	require.Len(t, records, 2)
	require.ElementsMatch(t, []string{"allowed-mock", "allowed-event"}, []string{records[0].ID, records[1].ID})
	stats, err := models.GetEventPipelineExecutionStatistics(queryCtx, 5)
	require.NoError(t, err)
	require.EqualValues(t, 2, stats.Total)
	missing, err := models.GetEventPipelineExecution(queryCtx, "denied-event")
	require.NoError(t, err)
	require.Nil(t, missing, "outside events must not resolve")
}

func TestManagedPipelineProcessorsKeepServerDestinationsLocal(t *testing.T) {
	require.True(t, managedPipelineProcessorAllowed("relabel", nil))
	require.True(t, managedPipelineProcessorAllowed("ai_summary", map[string]int64{"llm_config_id": 1}))
	require.False(t, managedPipelineProcessorAllowed("ai_summary", map[string]string{"url": "https://example.invalid"}))
	require.False(t, managedPipelineProcessorAllowed("callback", nil))
	require.False(t, managedPipelineProcessorAllowed("script", nil))
}
