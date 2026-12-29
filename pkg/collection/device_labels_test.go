package collection

import (
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/prompb"
	"github.com/stretchr/testify/require"
)

func TestLabelEditKeepsCollectionAndPing(t *testing.T) {
	s, scope, c, _, token := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}, &models.Board{}, &models.BoardPayload{}, &models.BoardBusigroup{}, &models.AlertRule{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	f := DeviceInput{Name: "ProLiant", Address: "192.0.2.35", GroupID: 1, CollectorID: c.ID, TemplateVersionID: iloEntry(t, s).PublishedVersionID, Parameters: map[string]any{"username": "monitor", "password": "synthetic"}, Enabled: true, Labels: map[string]string{"owner": "张三"}}
	d, err := s.SaveDevice(scope, "", "label-edit", f)
	require.NoError(t, err)
	snap, _, err := s.Provider(c.ID, token, "")
	require.NoError(t, err)
	samples := []prompb.TimeSeries{
		metric(d, iloHealth, 1, map[string]string{"owner": "张三", "sensor": "fan"}),
		metric(d, "redfish_up", 1, map[string]string{"owner": "张三"}),
		metric(d, "ping_result_code", 0, map[string]string{"owner": "张三", "target": d.Address}),
	}
	accepted, err := s.FilterSamples(c.WriterUser, samples)
	require.NoError(t, err)
	require.Len(t, accepted, 3)
	// Keep the pre-edit readings fixed. Status must stay healthy even
	// before the collector sends the next batch.
	var readings model.Matrix
	for _, ts := range accepted {
		m := model.Metric{}
		for _, l := range ts.Labels {
			m[model.LabelName(l.Name)] = model.LabelValue(l.Value)
		}
		value := model.SamplePair{Timestamp: model.Time(ts.Samples[0].Timestamp), Value: model.SampleValue(ts.Samples[0].Value)}
		readings = append(readings, &model.SampleStream{Metric: m, Values: []model.SamplePair{value}})
	}
	before, err := s.Device(scope, d.ID)
	require.NoError(t, err)
	for _, labels := range []map[string]string{
		{"owner": "张三", "oncall": "南院院区"},
		{"owner": "李四", "sensor": "custom"},
		{},
		{"owner": "张三"},
	} {
		edit := inputFromDevice(before)
		edit.Labels = labels
		after, err := s.SaveDevice(scope, d.ID, "", edit)
		require.NoError(t, err)
		require.Equal(t, before.RecordVersion+1, after.RecordVersion)
		require.Equal(t, before.DesiredRevision, after.DesiredRevision)
		require.Equal(t, before.PublicationVersion, after.PublicationVersion)
		require.Equal(t, before.LastReceivedAt, after.LastReceivedAt)
		state := evaluate(after, c, readings, time.Now().Unix(), 90, 30, []string{"redfish_up", iloHealth})
		require.Equal(t, "healthy", state.Health)
		require.Equal(t, labels, inputFromDevice(after).Labels)
		var target models.Target
		require.NoError(t, s.DB.First(&target, "ident = ?", d.Ident).Error)
		require.Equal(t, targetTags(labels), target.Tags)

		// Startup reconciliation must recreate the original task digest.
		require.NoError(t, s.SyncReachability())
		_, same, err := s.Provider(c.ID, token, snap.Version)
		require.NoError(t, err)
		require.True(t, same)
		accepted, err = s.FilterSamples(c.WriterUser, samples)
		require.NoError(t, err)
		require.Len(t, accepted, 3)
		for i, ts := range accepted {
			got := map[string]string{}
			for _, l := range ts.Labels {
				require.NotContains(t, got, l.Name)
				got[l.Name] = l.Value
			}
			for _, key := range []string{"owner", "oncall"} {
				if v, ok := labels[key]; ok {
					require.Equal(t, v, got[key])
				} else {
					require.NotContains(t, got, key)
				}
			}
			if i == 0 {
				require.Equal(t, "fan", got["sensor"])
			} else if i == 2 {
				require.Equal(t, d.Address, got["target"])
			}
		}
		before = after
	}
}

func TestFirstLabelThenChangeInterval(t *testing.T) {
	s, scope, c, cred, token := testStore(t)
	f := deviceInput(c, cred, "192.0.2.36")
	f.Labels = nil
	d, err := s.SaveDevice(scope, "", "first-label", f)
	require.NoError(t, err)
	edit := inputFromDevice(d)
	edit.Labels = map[string]string{"oncall": "南院院区"}
	updated, err := s.SaveDevice(scope, d.ID, "", edit)
	require.NoError(t, err)
	require.NoError(t, s.SyncReachability())
	_, same, err := s.Provider(c.ID, token, d.PublicationVersion)
	require.NoError(t, err)
	require.True(t, same)
	sample := metric(d, "snmp_up", 1, nil)
	out, err := s.FilterSamples(c.WriterUser, []prompb.TimeSeries{sample})
	require.NoError(t, err)
	require.Len(t, out, 1)
	require.Contains(t, out[0].Labels, prompb.Label{Name: "oncall", Value: "南院院区"})

	edit = inputFromDevice(updated)
	edit.IntervalSeconds = 60
	edit.Labels["oncall"] = "北院院区"
	changed, err := s.SaveDevice(scope, d.ID, "", edit)
	require.NoError(t, err)
	require.NotEqual(t, d.DesiredRevision, changed.DesiredRevision)
	snap, same, err := s.Provider(c.ID, token, d.PublicationVersion)
	require.NoError(t, err)
	require.False(t, same)
	for _, plugin := range []string{"snmp", "ping"} {
		require.Len(t, snap.Configs[plugin], 1)
		for _, cfg := range snap.Configs[plugin] {
			require.Contains(t, cfg.Config, "北院院区")
		}
	}
	out, err = s.FilterSamples(c.WriterUser, []prompb.TimeSeries{sample})
	require.NoError(t, err)
	require.Empty(t, out, "a real collection change must reject stale samples")
}
