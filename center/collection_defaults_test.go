package center

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/ccfos/nightingale/v6/conf"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/glebarez/sqlite"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestCollectionDefaultsAcrossUpgrades(t *testing.T) {
	const legacy = "[Center.Collection]\nEnable = false\n"
	const enabled = "[Center.Collection]\nEnable = true\n"
	const disabled = "ManagementDisabled = true\n"
	for _, tc := range []struct {
		name     string
		configs  []string
		expected []bool
	}{
		{"old default and explicit shutdown", []string{legacy, legacy, legacy + disabled, legacy + disabled, legacy, enabled}, []bool{true, true, false, false, false, true}},
		{"dormant provider stays off", []string{legacy + "ProviderEnable = true\n", legacy + "ProviderEnable = true\n"}, []bool{true, true}},
		{"fresh install then opt out", []string{"", "", legacy, legacy}, []bool{true, true, false, false}},
		{"old config replaced", []string{legacy, enabled, legacy, legacy}, []bool{true, true, false, false}},
		{"manual shutdown before first boot", []string{enabled + disabled, enabled + disabled, enabled}, []bool{false, false, true}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "config.toml")
			dbPath := filepath.Join(dir, "state.db")
			for i, section := range tc.configs {
				content := "[Alert.Heartbeat]\nIP = \"127.0.0.1\"\n" + section
				require.NoError(t, os.WriteFile(path, []byte(content), 0600))
				cfg, err := conf.InitCenterConfig(dir, "")
				require.NoError(t, err)
				db, err := gorm.Open(sqlite.Open(dbPath))
				require.NoError(t, err)
				pool, err := db.DB()
				require.NoError(t, err)
				require.NoError(t, db.AutoMigrate(&models.MonitorAudit{}))
				require.NoError(t, resolveCollectionDefaults(db, &cfg.Center.Collection))
				require.Equal(t, tc.expected[i], cfg.Center.Collection.Enable, "boot %d", i)
				require.False(t, cfg.Center.Collection.ProviderEnable)
				if cfg.Center.Collection.Enable {
					require.NotEmpty(t, cfg.Center.Collection.KeyFile)
				}
				var count int64
				require.NoError(t, db.Model(&models.MonitorAudit{}).Where("action = ?", "collection_default_enabled_v1").Count(&count).Error)
				if strings.HasPrefix(tc.configs[0], legacy) {
					require.EqualValues(t, 1, count)
				} else {
					require.Zero(t, count)
				}
				onDisk, err := os.ReadFile(path)
				require.NoError(t, err)
				require.Equal(t, content, string(onDisk))
				require.NoError(t, pool.Close())
			}
		})
	}
}
