package topology

import (
	"bytes"
	"context"
	"errors"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm/logger"
	"log"
	"testing"
	"time"
)

func TestQueueEmptyAndDatabaseErrorLogging(t *testing.T) {
	s := testStore(t)
	var output bytes.Buffer
	s.db.Logger = logger.New(log.New(&output, "", 0), logger.Config{LogLevel: logger.Error})
	for i := 0; i < 3; i++ {
		handled, err := s.processNext(t.Context())
		require.NoError(t, err)
		require.False(t, handled)
	}
	require.Empty(t, output.String(), "an empty queue must not produce SQL error logs")
	require.NoError(t, s.db.Migrator().DropTable(&models.TopologyVersion{}))
	output.Reset()
	handled, err := s.processNext(t.Context())
	require.Error(t, err)
	require.False(t, handled)
	require.Contains(t, output.String(), "no such table", "real query errors must remain visible")
}

func TestQueueClaimsOldestEligibleVersion(t *testing.T) {
	s := testStore(t)
	first, err := s.AddVersion(t.Context(), 0, 0, "editor", Metadata{Title: "first", Category: "logical"}, testVSD(), nil)
	require.NoError(t, err)
	second, err := s.AddVersion(t.Context(), 0, 0, "editor", Metadata{Title: "second", Category: "logical"}, testVSD(), nil)
	require.NoError(t, err)
	require.NoError(t, s.db.Model(&models.TopologyVersion{}).Where("id = ?", first.ID).Update("claim_until", time.Now().Add(time.Minute).UnixMilli()).Error)
	s.convert = func(context.Context, string, string) error { return errors.New("fixture conversion failure") }
	handled, err := s.processNext(t.Context())
	require.NoError(t, err)
	require.True(t, handled)
	var row models.TopologyVersion
	require.NoError(t, s.db.First(&row, second.ID).Error)
	require.Equal(t, Failed, row.Status)
	require.NoError(t, s.db.Model(&models.TopologyVersion{}).Where("id = ?", first.ID).Update("claim_until", 0).Error)
	handled, err = s.processNext(t.Context())
	require.NoError(t, err)
	require.True(t, handled)
	require.NoError(t, s.db.First(&row, second.ID).Error)
	handled, err = s.processNext(t.Context())
	require.NoError(t, err)
	require.False(t, handled)
}
