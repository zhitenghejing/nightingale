package collection

import (
	"strings"
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
)

func TestStandardMetricCatalog(t *testing.T) {
	s, scope, _, _, _ := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	v, err := s.Catalog()
	require.NoError(t, err)
	prefixes := map[string]string{linuxSSHIdent: "os_linux_x86arm_ssh_", linuxX86SNMPIdent: "os_linux_x86arm_snmp_", windowsSNMPIdent: "os_windows_x86_snmp_", iloIdent: "server_hpe_proliant_ilo_"}
	seen := map[string]bool{}
	for _, e := range v.Entries {
		for i, m := range e.Draft.Pack.Metrics {
			require.True(t, strings.HasPrefix(m.StandardCode, prefixes[e.Ident]), m.Name)
			require.Regexp(t, "^[a-z][a-z0-9_]+$", m.StandardCode)
			require.False(t, seen[m.StandardCode], m.StandardCode)
			seen[m.StandardCode] = true
			require.Equal(t, m.StandardCode, e.PublishedMetrics[i].StandardCode)
			require.Equal(t, m.StandardCode, e.Published.Definition.Pack.Metrics[i].StandardCode)
			if m.StandardCode == "os_linux_x86arm_ssh_cpu_usage_percent" {
				require.Equal(t, `100 * linux_ssh_cpu_usage_ratio{cpu="all"}`, m.Expression)
				require.Equal(t, "percent", m.Unit)
			}
		}
		draft := e.Draft
		draft.Pack.Metrics[0].Name = "自定义显示名"
		require.NoError(t, s.SaveCatalogDraft(scope, e.ComponentID, CatalogDraftInput{Definition: draft, RecordVersion: e.RecordVersion}, true))
		updated, err := s.CatalogEntry(e.ComponentID)
		require.NoError(t, err)
		require.Equal(t, e.PublishedMetrics[0].StandardCode, updated.PublishedMetrics[0].StandardCode)
	}
	require.Len(t, seen, 120)
	for _, prefix := range prefixes {
		if prefix == "server_hpe_proliant_ilo_" {
			require.True(t, seen[prefix+"cpu_count"])
		} else {
			require.True(t, seen[prefix+"cpu_usage_percent"])
		}
	}
}

func TestLinkedMetricRule(t *testing.T) {
	s, scope, _, _, _ := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	var component models.BuiltinComponent
	require.NoError(t, s.DB.Where("ident = ?", linuxSSHIdent).First(&component).Error)
	e, err := s.CatalogEntry(component.ID)
	require.NoError(t, err)
	input := CatalogDraftInput{Definition: e.Draft, RecordVersion: e.RecordVersion}
	pack := input.Definition.Pack
	threshold := 92.5
	c := &models.MetricCondition{Code: "os_linux_x86arm_ssh_cpu_usage_percent", Operator: ">", Threshold: &threshold}
	alert := pack.Alerts[0]
	alert.MetricCondition = c
	alert.ID = -120
	alert.Name = "CPU 使用率"
	pack.Alerts = append(pack.Alerts, alert)
	threshold = 101
	require.Error(t, s.SaveCatalogDraft(scope, component.ID, input, false))
	threshold = 92.5
	c.Operator = "or"
	require.Error(t, s.SaveCatalogDraft(scope, component.ID, input, false))
	c.Operator = ">"
	pack.Metrics[0].StandardCode = c.Code
	require.Error(t, s.SaveCatalogDraft(scope, component.ID, input, false))
	pack.Metrics = pack.Metrics[1:]
	require.NoError(t, s.SaveCatalogDraft(scope, component.ID, input, true))
	updated, err := s.CatalogEntry(component.ID)
	require.NoError(t, err)
	alerts := updated.Published.Definition.Pack.Alerts
	require.Equal(t, e.Published.Definition.Pack.Alerts[1].Content, alerts[1].Content)
	require.Contains(t, alerts[2].Content, `(100 * linux_ssh_cpu_usage_ratio{cpu=\"all\"}) \u003e 92.5`)
	require.Equal(t, c, alerts[2].MetricCondition)
	c.Code = "os_linux_x86arm_ssh_invalid"
	input.RecordVersion = updated.RecordVersion
	require.Error(t, s.SaveCatalogDraft(scope, component.ID, input, false))
}
