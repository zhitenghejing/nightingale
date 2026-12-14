package ormx

import (
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func installOldRoles(t *testing.T, db *gorm.DB) {
	t.Helper()
	data, err := os.ReadFile("testdata/legacy_roles.sql")
	require.NoError(t, err)
	for _, stmt := range strings.Split(strings.ReplaceAll(string(data), "`", ""), ";") {
		if strings.TrimSpace(stmt) != "" {
			require.NoError(t, db.Exec(stmt).Error)
		}
	}
	require.NoError(t, db.Create(&InitRole{Name: "v17-maintainer", Note: "V1.7 GVA-managed remote access"}).Error)
	for _, key := range []string{"/alert-cur-events", "/targets", "/targets/put"} {
		require.NoError(t, db.Create(&InitRoleOperation{RoleName: "v17-maintainer", Operation: key}).Error)
	}
}

func TestRetireUnusedRoles(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			config := isolatedDatabaseConfig(t, dialect)
			require.NoError(t, createDatabase(config, &gorm.Config{}))
			db := openTestDatabase(t, config)
			require.NoError(t, DataBaseInit(config, db))
			installOldRoles(t, db)
			const old = "Enable = false\nDefaultRoles = ['Standard']"
			const current = "Enable = false\nDefaultRoles = []"
			require.NoError(t, db.Create(&InitSSOConfig{Name: "LDAP", Content: old}).Error)
			upgrade := func() {
				t.Helper()
				require.NoError(t, RetireUnusedRoles(db, nil, map[string]string{"LDAP": current}))
			}
			upgrade()
			var roles []string
			require.NoError(t, db.Model(&InitRole{}).Pluck("name", &roles).Error)
			require.ElementsMatch(t, []string{"Admin", "ZT-maintainer", "员工只读"}, roles)
			var grants int64
			require.NoError(t, db.Model(&InitRoleOperation{}).Where("role_name IN ?", []string{"Standard", "Guest", "v17-maintainer"}).Count(&grants).Error)
			require.Zero(t, grants)
			var ldap InitSSOConfig
			require.NoError(t, db.First(&ldap, "name = ?", "LDAP").Error)
			require.Equal(t, current, ldap.Content)
			// A later administrator can deliberately recreate any of the old roles.
			installOldRoles(t, db)
			upgrade()
			var n int64
			require.NoError(t, db.Model(&InitRole{}).Count(&n).Error)
			require.EqualValues(t, 6, n)
		})
	}
}

func TestRetirementHonorsLocalRoleReferences(t *testing.T) {
	const legacyTemplate = "Enable = false\nDefaultRoles = ['Standard']"
	for _, tc := range []struct {
		scenario string
		keep     []string
	}{
		{"disabled-user", []string{"Standard", "v17-maintainer"}},
		{"local-changes", []string{"Standard", "Guest", "v17-maintainer"}},
		{"login-settings", []string{"Standard", "Guest", "v17-maintainer"}},
		{"saved-identical", []string{"Standard"}},
		{"similar-role", nil},
		{"dynamic", []string{"Standard", "Guest", "v17-maintainer"}},
	} {
		t.Run(tc.scenario, func(t *testing.T) {
			config := isolatedDatabaseConfig(t, "sqlite")
			db := openTestDatabase(t, config)
			require.NoError(t, DataBaseInit(config, db))
			installOldRoles(t, db)
			var proxy []string
			switch tc.scenario {
			case "disabled-user":
				require.NoError(t, db.Exec("ALTER TABLE users ADD COLUMN disabled INTEGER NOT NULL DEFAULT 0").Error)
				require.NoError(t, db.Exec("INSERT INTO users(username, nickname, roles, disabled) VALUES('inactive', 'Inactive', 'Custom  Standard v17-maintainer', 1)").Error)
			case "local-changes":
				require.NoError(t, db.Model(&InitRole{}).Where("name = ?", "Guest").Update("note", "Reviewer").Error)
				require.NoError(t, db.Where("role_name = ? AND operation = ?", "Standard", "/site-data/query").Delete(&InitRoleOperation{}).Error)
				require.NoError(t, db.Create(&InitRoleOperation{RoleName: "v17-maintainer", Operation: "/archives"}).Error)
			case "login-settings":
				proxy = []string{"Guest"}
				require.NoError(t, db.Create(&InitSSOConfig{Name: "LDAP", Content: "Enable = true\n[[RoleTeamMapping]]\nRoles = ['Standard']"}).Error)
				require.NoError(t, db.Create(&InitSSOConfig{Name: "feishu", Content: `{"enable":false,"default_roles":["v17-maintainer"]}`}).Error)
			case "saved-identical":
				require.NoError(t, db.Create(&InitSSOConfig{Name: "LDAP", Content: legacyTemplate, UpdateAt: 1}).Error)
			case "similar-role":
				require.NoError(t, db.Create(&InitSSOConfig{Name: "CAS", Content: "DefaultRoles = ['GuestSupport', 'NonStandard', 'v17-maintainer-old']"}).Error)
			case "dynamic":
				require.NoError(t, db.Create(&InitSSOConfig{Name: "OIDC", Content: "DefaultRoles = ['{{.defaultRole}}']"}).Error)
			}
			var before, after []InitSSOConfig
			require.NoError(t, db.Order("id").Find(&before).Error)
			require.NoError(t, RetireUnusedRoles(db, proxy, map[string]string{"LDAP": "Enable = false\nDefaultRoles = []"}))
			require.NoError(t, db.Order("id").Find(&after).Error)
			require.Equal(t, before, after)
			var roles []string
			require.NoError(t, db.Model(&InitRole{}).Where("name IN ?", []string{"Standard", "Guest", "v17-maintainer"}).Pluck("name", &roles).Error)
			require.ElementsMatch(t, tc.keep, roles)
		})
	}
}
