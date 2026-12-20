package knowledgebase

import (
	"bytes"
	"context"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
	"log"
	"testing"
	"time"
)

func TestQueueEmptyAndDatabaseErrorLogging(t *testing.T) {
	s := fixture(t)
	var output bytes.Buffer
	s.DB.Logger = logger.New(log.New(&output, "", 0), logger.Config{LogLevel: logger.Error})
	s.Summarize = func(context.Context, string) (string, error) { return "summary", nil }
	for i := 0; i < 3; i++ {
		handled, err := s.processSummary(t.Context())
		require.NoError(t, err)
		require.False(t, handled)
	}
	require.Empty(t, output.String(), "an empty queue must not produce SQL error logs")
	require.NoError(t, s.DB.Migrator().DropTable(&models.LibraryVersion{}))
	output.Reset()
	handled, err := s.processSummary(t.Context())
	require.Error(t, err)
	require.False(t, handled)
	require.Contains(t, output.String(), "no such table", "real query errors must remain visible")
}

func TestQueueSummarySkipsLeasedAndConsumesEligibleSource(t *testing.T) {
	s := fixture(t)
	first, _ := source(t, s, "first eligible chapter")
	second, _ := source(t, s, "second eligible chapter")
	require.NoError(t, s.Scan())
	for i := 0; i < 2; i++ {
		handled, err := s.processSource(t.Context())
		require.NoError(t, err)
		require.True(t, handled)
	}
	require.NoError(t, s.DB.Model(&models.LibraryVersion{}).Where("document_id=?", first.ID).Update("lease_until", time.Now().Add(time.Minute).Unix()).Error)
	var seen []string
	s.Summarize = func(_ context.Context, input string) (string, error) {
		seen = append(seen, input)
		return "summary", nil
	}
	handled, err := s.processSummary(t.Context())
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, seen, 1)
	require.Contains(t, seen[0], "second eligible chapter")
	require.NoError(t, s.DB.Model(&models.LibraryVersion{}).Where("document_id=?", second.ID).Update("summary_state", "ready").Error)
	require.NoError(t, s.DB.Model(&models.LibraryVersion{}).Where("document_id=?", first.ID).Update("lease_until", 0).Error)
	handled, err = s.processSummary(t.Context())
	require.NoError(t, err)
	require.True(t, handled)
	require.Len(t, seen, 2)
	require.Contains(t, seen[1], "first eligible chapter")
}
