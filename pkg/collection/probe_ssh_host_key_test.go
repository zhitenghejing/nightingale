package collection

import (
	"encoding/base64"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/prometheus/prompb"
	"github.com/stretchr/testify/require"
)

func TestSSHHostKeyDiscoveryRejectsForeignAndStaleResults(t *testing.T) {
	s, scope, collector, _, token := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	var component models.BuiltinComponent
	require.NoError(t, s.DB.First(&component, "ident = ?", linuxSSHIdent).Error)
	entry, err := s.CatalogEntry(component.ID)
	require.NoError(t, err)

	request := SSHHostKeyProbeInput{Address: "192.0.2.30", Port: 2222, GroupID: 1, CollectorID: collector.ID, TemplateVersionID: entry.PublishedVersionID}
	_, err = s.CreateSSHHostKeyProbe(Scope{ActorID: 2, ReadGroups: []int64{1}}, request)
	require.Error(t, err)
	probe, err := s.CreateSSHHostKeyProbe(scope, request)
	require.NoError(t, err)
	snapshot, _, err := s.Provider(collector.ID, token, "")
	require.NoError(t, err)
	require.Len(t, snapshot.Configs[sshPlugin], 1)
	for _, c := range snapshot.Configs[sshPlugin] {
		require.Contains(t, c.Config, "discover_host_key = true")
		require.Contains(t, c.Config, "192.0.2.30:2222")
	}

	fingerprint := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	result := prompb.TimeSeries{Labels: []prompb.Label{
		{Name: "__name__", Value: sshPlugin + "_host_key"}, {Name: "collection_mode", Value: "probe"},
		{Name: "collection_collector_id", Value: collector.ID}, {Name: "collection_revision", Value: probe.Revision},
		{Name: "probe_id", Value: probe.ID}, {Name: "fingerprint", Value: fingerprint},
	}}
	result.Samples = []prompb.Sample{{Timestamp: time.Now().UnixMilli(), Value: 1}}

	forwarded, err := s.FilterSamples("other-writer", []prompb.TimeSeries{result})
	require.NoError(t, err)
	require.Empty(t, forwarded)
	current, err := s.Probe(scope, probe.ID)
	require.NoError(t, err)
	require.Empty(t, current.Fingerprint)

	result.Samples[0].Timestamp = time.Now().Add(-2 * time.Minute).UnixMilli()
	forwarded, err = s.FilterSamples(collector.WriterUser, []prompb.TimeSeries{result})
	require.NoError(t, err)
	require.Empty(t, forwarded)
	current, err = s.Probe(scope, probe.ID)
	require.NoError(t, err)
	require.Empty(t, current.Fingerprint)

	result.Samples[0].Timestamp = time.Now().UnixMilli()
	forwarded, err = s.FilterSamples(collector.WriterUser, []prompb.TimeSeries{result})
	require.NoError(t, err)
	require.Empty(t, forwarded)
	current, err = s.Probe(scope, probe.ID)
	require.NoError(t, err)
	require.Equal(t, "passed", current.Result)
	require.Equal(t, fingerprint, current.Fingerprint)

	result.Labels[len(result.Labels)-1].Value = "SHA256:" + base64.RawStdEncoding.EncodeToString(append([]byte{1}, make([]byte, 31)...))
	_, err = s.FilterSamples(collector.WriterUser, []prompb.TimeSeries{result})
	require.NoError(t, err)
	current, err = s.Probe(scope, probe.ID)
	require.NoError(t, err)
	require.Equal(t, fingerprint, current.Fingerprint)
}
