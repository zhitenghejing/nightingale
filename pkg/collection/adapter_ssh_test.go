package collection

import (
	"encoding/base64"
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/prometheus/prompb"
	"github.com/stretchr/testify/require"
)

func TestLinuxSSHCollectionPublication(t *testing.T) {
	s, scope, collector, _, token := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}, &models.Board{}, &models.BoardPayload{}, &models.BoardBusigroup{}, &models.AlertRule{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	view, err := s.Catalog()
	require.NoError(t, err)
	var entry CatalogEntry
	for _, candidate := range view.Entries {
		if candidate.Ident == linuxSSHIdent {
			entry = candidate
		}
	}
	require.NotNil(t, entry.Published)
	require.Equal(t, 3, entry.Published.Version)
	require.True(t, entry.Onboarding.Ready)

	const password = "synthetic-ssh-fixture"
	hostKey := "SHA256:" + base64.RawStdEncoding.EncodeToString(make([]byte, 32))
	input := DeviceInput{
		Name: "Linux SSH fixture", Address: "192.0.2.35", GroupID: 1,
		CollectorID: collector.ID, TemplateVersionID: entry.PublishedVersionID, Enabled: true,
		Parameters: map[string]interface{}{"username": "monitor", "password": password, "host_key": "invalid"},
	}
	_, err = s.SaveDevice(scope, "", "invalid-ssh-fingerprint", input)
	require.ErrorContains(t, err, "SHA256")
	input.Parameters["host_key"] = hostKey
	device, err := s.SaveDevice(scope, "", "ssh-fixture", input)
	require.NoError(t, err)
	require.Equal(t, "ssh", device.Protocol)
	require.Equal(t, 22, device.Port)
	require.Equal(t, 12, device.TimeoutSeconds)
	require.NotContains(t, string(device.Parameters), password)
	const code = "os_linux_x86arm_ssh_cpu_usage_percent"
	queries, err := s.ProfileMetricQueries(device, []string{code, "CPU 使用率"})
	require.NoError(t, err)
	require.Equal(t, queries["CPU 使用率"], queries[code])
	for _, part := range []string{"100 * linux_ssh_cpu_usage_ratio", `cpu="all"`, device.ID, device.CollectorID, device.DesiredRevision} {
		require.Contains(t, queries[code], part)
	}

	snapshot, _, err := s.Provider(collector.ID, token, "")
	require.NoError(t, err)
	require.Len(t, snapshot.Configs[sshPlugin], 1)
	require.Len(t, snapshot.Configs["ping"], 1)
	require.Empty(t, snapshot.Configs["snmp"])
	decoded, err := decodeHistorical(snapshot.Configs, collector.ID)
	require.NoError(t, err)
	require.Equal(t, hostKey, decoded[device.ID].parameters["host_key"])
	require.Equal(t, password, decoded[device.ID].secrets["password"])

	expected := metric(device, "linux_ssh_up", 1, nil)
	accepted, err := s.FilterSamples(collector.WriterUser, []prompb.TimeSeries{
		expected, metric(device, "snmp_up", 1, nil), metric(device, "mysql_up", 1, nil),
	})
	require.NoError(t, err)
	require.Len(t, accepted, 1)
	accepted, err = s.FilterSamples("other-writer", []prompb.TimeSeries{expected})
	require.NoError(t, err)
	require.Empty(t, accepted)

	probeInput := inputFromDevice(device)
	probeInput.ProbeDeviceID = device.ID
	probe, err := s.CreateProbe(scope, probeInput)
	require.NoError(t, err)
	current, _, err := s.Provider(collector.ID, token, "")
	require.NoError(t, err)
	require.Len(t, current.Configs[sshPlugin], 2)
	decoded, err = decodeHistorical(current.Configs, collector.ID)
	require.NoError(t, err)
	require.Len(t, decoded, 1, "temporary probes must never restore as managed devices")
	require.NoError(t, s.CancelProbe(scope, probe.ID))
}
