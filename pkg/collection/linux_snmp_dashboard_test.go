package collection

import (
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/common/model"
	"github.com/stretchr/testify/require"
)

func TestLinuxSNMPDashboardQueries(t *testing.T) {
	for panel, count := range map[string]int{"network": 4, "process": 2, "ports": 5} {
		queries, err := linuxSNMPPanelQueries(models.MonitorDevice{ID: "device", DesiredRevision: "revision", CollectorID: "collector"}, panel)
		require.NoError(t, err)
		require.Len(t, queries, count)
		for _, query := range queries {
			require.Contains(t, query, `collection_revision="revision"`)
		}
	}
}

func TestLinuxSNMPListenerSeriesUsesCurrentRowsAndClosestProcess(t *testing.T) {
	now := model.TimeFromUnix(100)
	row := func(index, process string, at model.Time, value model.SampleValue) *model.SampleStream {
		return &model.SampleStream{Metric: model.Metric{"index": model.LabelValue(index), "process": model.LabelValue(process)},
			Values: []model.SamplePair{{Timestamp: at, Value: value}}}
	}
	results := map[string]model.Value{
		"tcp":        model.Matrix{row("1.4.127.0.0.1.22", "", now, 14), row("2.16.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.1.443", "", now, 15)},
		"udp":        model.Matrix{row("1.4.0.0.0.0.53.0.0.0.1", "", now, 16), row("1.4.0.0.0.0.555.1.4.192.0.2.1.53.1", "", now, 17)},
		"tcp_legacy": model.Matrix{row("127.0.0.1.22.0.0.0.0.0", "", now, 2), row("127.0.0.1.99.0.0.0.0.0", "", model.TimeFromUnix(70), 2)},
		"udp_legacy": model.Matrix{row("127.0.0.2.54", "", now, 54)},
		"process":    model.Matrix{row("14", "sshd", now, 2048), row("16", "expired", model.TimeFromUnix(70), 4096)},
	}
	actual := LinuxSNMPListenerSeries(results, now)
	require.Len(t, actual, 4)
	require.Equal(t, model.Metric{"address": "127.0.0.1", "port": "22", "protocol": "tcp", "process": "sshd"}, actual[0].Metric)
	require.Equal(t, model.LabelValue("::1"), actual[1].Metric["address"])
	require.Equal(t, model.LabelValue("PID 16"), actual[2].Metric["process"])
	require.Equal(t, model.LabelValue(""), actual[3].Metric["process"])
}
