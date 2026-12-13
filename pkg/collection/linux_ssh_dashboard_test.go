package collection

import (
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/require"
)

func TestLinuxSSHPanelQueriesScopeEveryMetric(t *testing.T) {
	device := models.MonitorDevice{Protocol: "ssh", ID: "device", CollectorID: "collector", DesiredRevision: "revision"}
	panels := map[string]int{"asset": 4, "cpu": 4, "memory": 9, "network": 4, "disk": 4, "io": 4, "process": 3, "ports": 1}
	for panel, count := range panels {
		t.Run(panel, func(t *testing.T) {
			queries, err := LinuxSSHPanelQueries(device, panel)
			require.NoError(t, err)
			require.Len(t, queries, count)
			for _, query := range queries {
				expr, err := parser.ParseExpr(query)
				require.NoError(t, err)
				parser.Inspect(expr, func(node parser.Node, _ []parser.Node) error {
					if vector, ok := node.(*parser.VectorSelector); ok {
						require.Regexp(t, "^(linux_ssh_|ping_)", vector.Name)
						actual := map[string]string{}
						for _, matcher := range vector.LabelMatchers {
							actual[matcher.Name] = matcher.Value
						}
						require.Equal(t, device.ID, actual["collection_device_id"])
						require.Equal(t, device.CollectorID, actual["collection_collector_id"])
						require.Equal(t, device.DesiredRevision, actual["collection_revision"])
						require.Equal(t, "managed", actual["collection_mode"])
					}
					return nil
				})
			}
		})
	}
	_, err := LinuxSSHPanelQueries(device, "unknown")
	require.Error(t, err)
	_, err = LinuxSSHPanelQueries(models.MonitorDevice{Protocol: "snmp_v2c"}, "cpu")
	require.Error(t, err)
}
