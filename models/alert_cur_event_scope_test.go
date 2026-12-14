package models

import (
	"context"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestAlertCurEventStatisticsByGroupsExcludesOtherGroups(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	require.NoError(t, db.AutoMigrate(&AlertCurEvent{}, &AlertHisEvent{}))
	now := time.Now()
	for groupID := int64(1); groupID <= 2; groupID++ {
		require.NoError(t, db.Create(&AlertCurEvent{GroupId: groupID, TriggerTime: now.Unix()}).Error)
		require.NoError(t, db.Create(&AlertHisEvent{GroupId: groupID, TriggerTime: now.Unix()}).Error)
	}
	modelCtx := ctx.NewContext(context.Background(), db, true)
	want := map[string]interface{}{"total": int64(1), "total_24_ago": int64(0), "total_today": int64(1), "total_week": int64(1)}
	require.Equal(t, want, AlertCurEventStatisticsByGroups(modelCtx, now, []int64{1}))
	want["total"], want["total_today"], want["total_week"] = int64(0), int64(0), int64(0)
	require.Equal(t, want, AlertCurEventStatisticsByGroups(modelCtx, now, nil))
	require.Equal(t, int64(2), AlertCurEventStatistics(modelCtx, now)["total"])
}
