package ormx

import (
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

func TestSitePresetSQLMatchesCatalog(t *testing.T) {
	ops, err := cconf.MaintainerOperations()
	require.NoError(t, err)
	require.NotContains(t, ops, "/help/notification-settings", "the retired SMTP and script settings page requires local administration")
	require.Contains(t, ops, "/notification-channels/put")
	var business []string
	for name := range ops {
		business = append(business, name)
	}
	for _, file := range []string{"sqlite.sql", "initsql/a-n9e.sql", "compose-postgres/initsql_for_postgres/a-n9e-for-Postgres.sql"} {
		t.Run(file, func(t *testing.T) {
			sql, err := os.ReadFile("../../docker/" + file)
			require.NoError(t, err)
			var names []string
			for _, match := range regexp.MustCompile("(?i)insert into .?role.?\\(name, note\\) values\\('([^']+)'").FindAllStringSubmatch(string(sql), -1) {
				names = append(names, match[1])
			}
			require.ElementsMatch(t, []string{"Admin", "ZT-maintainer", "员工只读"}, names)
			for _, match := range regexp.MustCompile("(?i)insert into .?role_operation.?\\(role_name, operation\\) values\\('([^']+)'").FindAllStringSubmatch(string(sql), -1) {
				require.Contains(t, names, match[1])
			}
			for role, expected := range map[string][]string{cconf.EmployeeRole: cconf.EmployeeOperations(), cconf.MaintainerRole: business} {
				var got []string
				for _, match := range regexp.MustCompile("\\('"+role+"', '(/[^']+)'\\)").FindAllStringSubmatch(string(sql), -1) {
					got = append(got, match[1])
				}
				require.ElementsMatch(t, expected, got, role)
			}
		})
	}
}

// Earlier stock roles included the retired notification settings page.
// Reconstruct the shipped grant set so these tests cover the original hashes.
func withLegacySettings(t *testing.T, db *gorm.DB) {
	t.Helper()
	require.NoError(t, db.Create(&InitRoleOperation{RoleName: cconf.MaintainerRole, Operation: "/help/notification-settings"}).Error)
}

func withLegacyRoles(t *testing.T, db *gorm.DB) {
	t.Helper()
	sql, err := os.ReadFile("testdata/legacy_roles.sql")
	require.NoError(t, err)
	require.NoError(t, db.Exec(string(sql)).Error)
	// Simulate the original catalog before the site-data operation split.
	require.NoError(t, db.Where("role_name IN ? AND operation = ?", []string{"Guest", "Standard"}, "/site-data/query").Delete(&InitRoleOperation{}).Error)
}

func TestSitePresetUpgradePreservesSiteChoices(t *testing.T) {
	for _, mode := range []string{"stock", "custom", "collision"} {
		t.Run(mode, func(t *testing.T) {
			db := openTestDatabase(t, isolatedDatabaseConfig(t, "sqlite"))
			require.NoError(t, db.AutoMigrate(&InitRole{}, &InitRoleOperation{}, &InitUserGroup{}, &InitBusiGroup{}, &InitBusiGroupMember{}))
			withLegacyRoles(t, db)
			for _, role := range []string{"Admin", cconf.MaintainerRole} {
				require.NoError(t, db.Create(&InitRole{Name: role}).Error)
			}
			for _, id := range []uint64{1, 2} {
				require.NoError(t, db.Create(&InitBusiGroup{ID: id, Name: string(rune('A' + id))}).Error)
			}
			// A site may already use team 2. Only the new team can receive this grant.
			for _, name := range []string{"default", "existing"} {
				require.NoError(t, db.Create(&InitUserGroup{Name: name}).Error)
			}
			if mode == "collision" {
				require.NoError(t, db.Create(&InitUserGroup{Name: cconf.EmployeeTeam, CreateBy: "someone"}).Error)
			}
			sql, err := os.ReadFile("../../docker/sqlite.sql")
			require.NoError(t, err)
			for _, m := range regexp.MustCompile("\\('(ZT-maintainer)', '(/[^']+)'\\)").FindAllStringSubmatch(string(sql), -1) {
				if slices.Contains(splitBusinessOperations, m[2]) || slices.Contains(splitListOperations, m[2]) || mode == "custom" && m[2] == "/archives" {
					continue
				}
				require.NoError(t, db.Create(&InitRoleOperation{RoleName: m[1], Operation: m[2]}).Error)
			}
			withLegacySettings(t, db)
			require.NoError(t, SeedMaintainer(db))
			var staff []InitUserGroup
			require.NoError(t, db.Where("create_by = ?", cconf.EmployeeTeamOwner).Find(&staff).Error)
			if mode == "collision" {
				require.Empty(t, staff)
				return
			}
			require.Len(t, staff, 1)
			require.Greater(t, staff[0].ID, uint64(2))
			var memberships []InitBusiGroupMember
			require.NoError(t, db.Find(&memberships).Error)
			require.Len(t, memberships, 1)
			require.Equal(t, "ro", memberships[0].PermFlag)
			require.Equal(t, int64(1), memberships[0].BusiGroupID)
			for _, check := range []struct {
				role, key string
				want      bool
			}{
				{"Guest", "/site-data/query", true}, {"Standard", "/site-data/query", true},
				{cconf.MaintainerRole, "/archives", mode == "stock"},
				{cconf.MaintainerRole, "/archives/restore", mode == "stock"},
				{cconf.MaintainerRole, "/help/notification-settings", mode == "custom"},
			} {
				var n int64
				require.NoError(t, db.Model(&InitRoleOperation{}).Where("role_name = ? AND operation = ?", check.role, check.key).Count(&n).Error)
				require.Equal(t, check.want, n == 1, strings.Join([]string{check.role, check.key}, " "))
			}
			require.NoError(t, db.Where("user_group_id = ?", staff[0].ID).Delete(&InitBusiGroupMember{}).Error)
			require.NoError(t, db.Session(&gorm.Session{AllowGlobalUpdate: true}).Delete(&InitRoleOperation{}).Error)
			require.NoError(t, SeedMaintainer(db))
			var n int64
			require.NoError(t, db.Model(&InitRoleOperation{}).Count(&n).Error)
			require.Zero(t, n)
			require.NoError(t, db.Model(&InitBusiGroupMember{}).Count(&n).Error)
			require.Zero(t, n)
		})
	}
}

// A preview can already have the employee preset while its role catalog
// is still at the preceding release. Migration must have its own marker.
func TestOperationUpgradeIsIndependentAndRunsOnce(t *testing.T) {
	db := openTestDatabase(t, isolatedDatabaseConfig(t, "sqlite"))
	require.NoError(t, DataBaseInit(DBConfig{DBType: "sqlite"}, db))
	withLegacySettings(t, db)
	allSplits := slices.Concat(splitBusinessOperations, splitListOperations)
	require.NoError(t, db.Where("ckey IN ?", []string{"n9e.role-operations.v2", "n9e.role-operations.v3"}).Delete(&InitConfig{}).Error)
	withLegacyRoles(t, db)
	remove := func() {
		require.NoError(t, db.Where("role_name = ? AND operation IN ?", cconf.MaintainerRole, allSplits).Delete(&InitRoleOperation{}).Error)
	}
	remove()
	for _, want := range []int64{int64(len(allSplits)), 0} {
		require.NoError(t, SeedMaintainer(db))
		var got int64
		require.NoError(t, db.Model(&InitRoleOperation{}).Where("role_name = ? AND operation IN ?", cconf.MaintainerRole, allSplits).Count(&got).Error)
		require.Equal(t, want, got)
		remove()
	}
}

func TestListOperationStepLeavesLocalChangesAlone(t *testing.T) {
	db := openTestDatabase(t, isolatedDatabaseConfig(t, "sqlite"))
	require.NoError(t, DataBaseInit(DBConfig{DBType: "sqlite"}, db))
	withLegacySettings(t, db)
	require.NoError(t, db.Where("ckey=?", "n9e.role-operations.v3").Delete(&InitConfig{}).Error)
	for _, want := range []int64{int64(len(splitListOperations)), 0} {
		require.NoError(t, db.Where("role_name = ? AND operation IN ?", cconf.MaintainerRole, splitListOperations).Delete(&InitRoleOperation{}).Error)
		require.NoError(t, SeedMaintainer(db))
		var got int64
		require.NoError(t, db.Model(&InitRoleOperation{}).Where("role_name = ? AND operation IN ?", cconf.MaintainerRole, splitListOperations).Count(&got).Error)
		require.Equal(t, want, got)
	}
}
