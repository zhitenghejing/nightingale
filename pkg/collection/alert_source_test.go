package collection

import (
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/stretchr/testify/require"
)

func TestManagedAlertSourcePersistence(t *testing.T) {
	s, scope, c, _, token := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}, &models.Board{}, &models.BoardPayload{}, &models.BoardBusigroup{}, &models.AlertRule{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	entry := iloEntry(t, s)
	f := DeviceInput{Name: "ProLiant", Address: "192.0.2.85", GroupID: 1, CollectorID: c.ID, TemplateVersionID: entry.PublishedVersionID, Parameters: map[string]any{"username": "monitor", "password": "synthetic"}, Enabled: true}
	d, err := s.SaveDevice(scope, "", "source-persistence", f)
	require.NoError(t, err)
	state, err := deviceProfileState(d)
	require.NoError(t, err)
	require.Len(t, state.Rules, 2)
	read := func(id int64) map[string]any {
		var r models.AlertRule
		require.NoError(t, s.DB.First(&r, "id = ?", id).Error)
		require.NoError(t, r.DB2FE())
		return r.RuleConfigJson.(map[string]any)
	}
	// Recreate a pre-upgrade database: one untouched and one manually edited rule.
	expected := read(state.Rules[0].ID)
	for i, ref := range state.Rules {
		cfg := read(ref.ID)
		q := singleAlertQuery(cfg)
		require.Equal(t, map[string]any{"component_id": float64(entry.ComponentID), "version": float64(entry.Published.Version), "rule_id": float64(ref.SourceID)}, q["collection_source"])
		delete(q, "collection_source")
		by := "collection"
		if i == 1 {
			by = "user"
		}
		require.NoError(t, s.DB.Model(&models.AlertRule{}).Where("id = ?", ref.ID).Updates(map[string]any{"rule_config": string(canonical(cfg)), "update_by": by}).Error)
	}
	require.NoError(t, s.DB.Where("action = ?", "collection_alert_sources_v1").Delete(&models.MonitorAudit{}).Error)
	edit := inputFromDevice(d)
	edit.Labels = map[string]string{"oncall": "南院院区"}
	d, err = s.SaveDevice(scope, d.ID, "", edit)
	require.NoError(t, err)
	s = &Store{DB: s.DB, Keys: s.Keys}
	for i := 0; i < 2; i++ {
		require.NoError(t, s.EnsureBuiltinCatalog())
		require.NoError(t, s.SyncReachability())
		require.Equal(t, expected, read(state.Rules[0].ID))
		require.NotContains(t, singleAlertQuery(read(state.Rules[1].ID)), "collection_source")
	}
	// A batch severity change must not discard the template association.
	var rule models.AlertRule
	require.NoError(t, s.DB.First(&rule, "id = ?", state.Rules[0].ID).Error)
	require.NoError(t, rule.UpdateColumn(&nctx.Context{DB: s.DB, IsCenter: true}, "severity", float64(4)))
	singleAlertQuery(expected)["severity"] = float64(4)
	require.Equal(t, expected, read(rule.Id))
	var audit models.MonitorAudit
	require.NoError(t, s.DB.First(&audit, "action = ?", "collection_alert_sources_v1").Error)
	require.JSONEq(t, `{"updated":1}`, string(audit.Detail))
	restored, err := s.Device(scope, d.ID)
	require.NoError(t, err)
	require.Equal(t, edit.Labels, inputFromDevice(restored).Labels)
	require.Equal(t, d.DesiredRevision, restored.DesiredRevision)
	_, same, err := s.Provider(c.ID, token, d.PublicationVersion)
	require.NoError(t, err)
	require.True(t, same)
}
