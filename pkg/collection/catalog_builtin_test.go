package collection

import (
	"encoding/json"
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
)

func TestBundledHostTemplates(t *testing.T) {
	s, scope, _, _, _ := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	view, err := s.Catalog()
	require.NoError(t, err)
	entries := map[string]CatalogEntry{}
	for _, row := range view.Entries {
		entries[row.Ident] = row
	}
	require.Len(t, entries, 3)
	require.Equal(t, linuxSSHLogo, entries[linuxSSHIdent].Logo)
	require.Equal(t, linuxSNMPLogo, entries[linuxX86SNMPIdent].Logo)
	entry := entries[linuxX86SNMPIdent]
	require.Equal(t, "SNMP采集", entry.Name)
	require.NotNil(t, entry.Published)
	require.Equal(t, 4, entry.Published.Version)
	require.Equal(t, []string{"主机系统", "Linux", "x86/ARM"}, entry.Published.CategoryPath)
	require.True(t, entry.Onboarding.Ready)
	pack := entry.Published.Definition.Pack
	require.Equal(t, entry.ComponentID, pack.ComponentID)
	require.Len(t, pack.Metrics, 34)
	require.Len(t, pack.Dashboards, 1)
	require.Len(t, pack.Alerts, 5)
	config, err := s.TemplateConfig(entry.PublishedVersionID)
	require.NoError(t, err)
	require.Contains(t, config.MetricNames(), "snmp_linux_network_in_octets64")
	require.Contains(t, config.MetricNames(), "snmp_linux_process_memory_kib")
	require.Contains(t, config.MetricNames(), "snmp_linux_tcp_listener_pid")
	require.NotContains(t, config.RequiredMetrics, "snmp_linux_tcp_listener_pid")

	for _, test := range []struct {
		ident           string
		path            []string
		adapter         string
		metrics, alerts int
	}{
		{linuxSSHIdent, []string{"主机系统", "Linux", "x86/ARM"}, "ssh", 56, 2},
		{"template_35634794e1624c6caa0c84788f467977", []string{"主机系统", "Windows", "x86"}, "snmp_v2c", 11, 7},
	} {
		row := entries[test.ident]
		require.NotNil(t, row.Published)
		require.Equal(t, test.path, row.Published.CategoryPath)
		require.True(t, row.Onboarding.Ready)
		def := row.Published.Definition
		require.Equal(t, test.adapter, def.Adapter)
		require.Equal(t, row.ComponentID, def.Pack.ComponentID)
		require.Len(t, def.Pack.Metrics, test.metrics)
		require.Len(t, def.Pack.Dashboards, 1)
		require.Len(t, def.Pack.Alerts, test.alerts)
		for _, resource := range def.Pack.Alerts {
			var rule models.AlertRule
			require.NoError(t, json.Unmarshal([]byte(resource.Content), &rule))
			require.Empty(t, rule.NotifyChannelsJSON)
			require.Empty(t, rule.PipelineConfigs)
		}
	}

	metadata := CatalogMetadata{CategoryID: entry.CategoryID, Name: "本地 Linux SNMP", RecordVersion: entry.RecordVersion}
	require.NoError(t, s.SaveCatalogMetadata(scope, entry.ComponentID, metadata))
	require.NoError(t, s.EnsureBuiltinCatalog())
	edited, err := s.CatalogEntry(entry.ComponentID)
	require.NoError(t, err)
	require.Equal(t, metadata.Name, edited.Name)
	require.Equal(t, entry.PublishedVersionID, edited.PublishedVersionID)

	require.NoError(t, s.DeleteCatalog(scope, entry.ComponentID, edited.RecordVersion))
	require.NoError(t, s.EnsureBuiltinCatalog())
	view, err = s.Catalog()
	require.NoError(t, err)
	require.Len(t, view.Entries, 2, "restarts must respect local deletion")
	for _, row := range view.Entries {
		require.NotEqual(t, linuxX86SNMPIdent, row.Ident)
	}
}

func TestBundledSSHLogoPreservesLocalChoice(t *testing.T) {
	for _, logo := range []string{"/image/custom.png", linuxAgentLogo} {
		t.Run(logo, func(t *testing.T) {
			s, scope, _, _, _ := testStore(t)
			before := seedLegacyHostCatalog(t, s)[linuxSSHIdent]
			require.NoError(t, s.SaveCatalogMetadata(scope, before.ComponentID, CatalogMetadata{
				CategoryID: before.CategoryID, Name: before.Name, Logo: logo, RecordVersion: before.RecordVersion,
			}))
			require.NoError(t, s.EnsureBuiltinCatalog())
			after, err := s.CatalogEntry(before.ComponentID)
			require.NoError(t, err)
			require.Equal(t, logo, after.Logo)
			require.Equal(t, before.RecordVersion+1, after.RecordVersion)
			require.Equal(t, before.PublishedVersionID, after.PublishedVersionID)
			var component models.BuiltinComponent
			require.NoError(t, s.DB.First(&component, before.ComponentID).Error)
			require.Equal(t, linuxAgentLogo, component.Logo)
		})
	}
}

func TestBundledLinuxSNMPPreservesExistingTemplate(t *testing.T) {
	s, scope, _, _, _ := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}))
	categoryID, err := seedCategory(s.DB, []string{"主机系统", "Linux", "x86/ARM"})
	require.NoError(t, err)
	id, err := s.CreateCatalog(scope, CatalogCreateInput{CategoryID: categoryID, Name: "SNMP采集"})
	require.NoError(t, err)
	require.NoError(t, s.EnsureBuiltinCatalog())

	var rows []models.MonitorCatalog
	require.NoError(t, s.DB.Where("category_id = ? AND name = ?", categoryID, "SNMP采集").Find(&rows).Error)
	require.Len(t, rows, 1)
	require.Equal(t, id, rows[0].ComponentID)
	require.Empty(t, rows[0].PublishedVersionID)
}

func seedLegacyHostCatalog(t *testing.T, s *Store) map[string]models.MonitorCatalog {
	t.Helper()
	if s.DB.Dialector.Name() == "postgres" {
		require.NoError(t, s.DB.AutoMigrate(&models.PostgresBuiltinComponent{}))
	} else {
		require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}))
	}
	x86 := []string{"主机系统", "Linux", "X86"}
	arm := []string{"主机系统", "Linux", "ARM"}
	rows := map[string]models.MonitorCatalog{}
	for _, tpl := range []builtinCatalogTemplate{
		{linuxSSHIdent, "SSH采集", linuxAgentLogo, []string{"主机系统", "Linux", "x86/ARM"}, 3, linuxSSH},
		{linuxX86SNMPIdent, linuxSNMPName, linuxSNMPLogo, x86, 3, linuxX86SNMP},
		{linuxX86AgentIdent, "Agent采集", linuxAgentLogo, x86, 0, linuxX86Agent},
		{linuxARMSNMPIdent, linuxSNMPName, linuxSNMPLogo, arm, 2, linuxARMSNMP},
		{linuxARMAgentIdent, "Agent采集", linuxAgentLogo, arm, 0, linuxARMAgent},
	} {
		require.NoError(t, s.installBuiltinCatalog(s.DB, tpl))
		var row models.MonitorCatalog
		require.NoError(t, s.DB.Where("component_id IN (?)", s.DB.Model(&models.BuiltinComponent{}).Select("id").Where("ident = ?", tpl.ident)).First(&row).Error)
		rows[tpl.ident] = row
	}
	return rows
}

func TestHostCatalogMigration(t *testing.T) {
	s, _, _, _, _ := testStore(t)
	verifyHostCatalogMigration(t, s)
}

func verifyHostCatalogMigration(t *testing.T, s *Store) {
	t.Helper()
	rows := seedLegacyHostCatalog(t, s)
	old := rows[linuxX86SNMPIdent]
	var snapshot models.MonitorTemplateVersion
	require.NoError(t, s.DB.First(&snapshot, "id = ?", old.PublishedVersionID).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, s.EnsureBuiltinCatalog())
		var active []models.MonitorCatalog
		idents := []string{linuxX86SNMPIdent, linuxSSHIdent, windowsSNMPIdent, linuxX86AgentIdent, linuxARMAgentIdent, linuxARMSNMPIdent}
		ids := s.DB.Model(&models.BuiltinComponent{}).Select("id").Where("ident IN ?", idents)
		require.NoError(t, s.DB.Where("deleted = ? AND component_id IN (?)", false, ids).Find(&active).Error)
		require.Len(t, active, 3)
		ssh := rows[linuxSSHIdent]
		var component models.BuiltinComponent
		require.NoError(t, s.DB.First(&component, ssh.ComponentID).Error)
		require.Equal(t, linuxSSHLogo, component.Logo)
		var migrated models.MonitorCatalog
		require.NoError(t, s.DB.First(&migrated, "component_id = ?", ssh.ComponentID).Error)
		ssh.Logo = models.MonitorText(linuxSSHLogo)
		ssh.RecordVersion++
		require.Equal(t, ssh, migrated, "only the SSH icon and record version should change, once")
		var current models.MonitorCatalog
		require.NoError(t, s.DB.First(&current, "component_id = ?", old.ComponentID).Error)
		path, err := categoryPath(s.DB, current.CategoryID)
		require.NoError(t, err)
		require.Equal(t, []string{"主机系统", "Linux", "x86/ARM"}, path)
		require.EqualValues(t, 2, current.RecordVersion)
		require.NotEqual(t, old.PublishedVersionID, current.PublishedVersionID)
		var previous models.MonitorTemplateVersion
		require.NoError(t, s.DB.First(&previous, "id = ?", old.PublishedVersionID).Error)
		require.Equal(t, snapshot, previous)
		var count int64
		require.NoError(t, s.DB.Model(&models.MonitorCategory{}).Where("id IN ?", []string{old.CategoryID, rows[linuxARMSNMPIdent].CategoryID}).Count(&count).Error)
		require.Zero(t, count)
	}
}

func TestHostCatalogKeepsLocalChangesAndDeviceSnapshots(t *testing.T) {
	s, scope, _, _, _ := testStore(t)
	rows := seedLegacyHostCatalog(t, s)
	agent := rows[linuxX86AgentIdent]
	require.NoError(t, s.SaveCatalogMetadata(scope, agent.ComponentID, CatalogMetadata{CategoryID: agent.CategoryID, Name: "本地 Agent", RecordVersion: 1}))
	arm := rows[linuxARMSNMPIdent]
	require.NoError(t, s.DB.Create(&models.MonitorDevice{ID: "bound", Ident: "bound", TemplateVersionID: arm.PublishedVersionID}).Error)
	dst, err := seedCategory(s.DB, []string{"主机系统", "Linux", "x86/ARM"})
	require.NoError(t, err)
	id, err := s.CreateCatalog(scope, CatalogCreateInput{CategoryID: dst, Name: linuxSNMPName})
	require.NoError(t, err)
	require.NoError(t, s.EnsureBuiltinCatalog())
	for _, original := range []models.MonitorCatalog{arm, rows[linuxX86SNMPIdent]} {
		var current models.MonitorCatalog
		require.NoError(t, s.DB.First(&current, "component_id = ?", original.ComponentID).Error)
		require.Equal(t, original, current)
	}
	var local models.MonitorCatalog
	require.NoError(t, s.DB.Where("deleted = ?", false).First(&local, "component_id = ?", agent.ComponentID).Error)
	require.Equal(t, "本地 Agent", local.Name)
	var device models.MonitorDevice
	require.NoError(t, s.DB.First(&device, "id = ?", "bound").Error)
	require.Equal(t, arm.PublishedVersionID, device.TemplateVersionID)
	var duplicate models.MonitorCatalog
	require.NoError(t, s.DB.First(&duplicate, "component_id = ?", id).Error)
	require.Empty(t, duplicate.PublishedVersionID)
}
