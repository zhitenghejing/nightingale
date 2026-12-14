package ormx

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/internal/testenv"
	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func openTestDatabase(t *testing.T, config DBConfig) *gorm.DB {
	t.Helper()
	var dialect gorm.Dialector
	switch config.DBType {
	case "mysql":
		dialect = mysql.Open(config.DSN)
	case "postgres":
		dialect = postgres.Open(config.DSN)
	case "sqlite":
		dialect = sqlite.Open(config.DSN)
	}
	db, err := gorm.Open(dialect, &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	return db
}

// External services need database creation privileges. Only this generated DB
// is initialized and dropped; the database named in the input DSN is untouched.
func isolatedDatabaseConfig(t *testing.T, dialect string) DBConfig {
	t.Helper()
	if dialect == "sqlite" {
		return DBConfig{DBType: dialect, DSN: filepath.Join(t.TempDir(), "n9e.db")}
	}
	name := fmt.Sprintf("n9e_test_%d", time.Now().UnixNano())
	config := DBConfig{DBType: dialect}
	admin := DBConfig{DBType: dialect}
	if dialect == "mysql" {
		parsed, err := mysqlDriver.ParseDSN(testenv.Require(t, "N9E_TEST_MYSQL_DSN"))
		require.NoError(t, err)
		parsed.DBName = ""
		admin.DSN = parsed.FormatDSN()
		parsed.DBName = name
		config.DSN = parsed.FormatDSN()
	} else {
		dsn := testenv.Require(t, "N9E_TEST_POSTGRES_DSN")
		require.False(t, strings.Contains(dsn, "://"), "PostgreSQL tests use keyword=value DSNs, like the database creation implementation")
		var fields []string
		for _, field := range strings.Fields(dsn) {
			if !strings.HasPrefix(field, "dbname=") {
				fields = append(fields, field)
			}
		}
		base := strings.Join(fields, " ")
		admin.DSN = base + " dbname=postgres"
		config.DSN = base + " dbname=" + name
	}
	db := openTestDatabase(t, admin)
	t.Cleanup(func() { require.NoError(t, db.Exec("DROP DATABASE IF EXISTS "+name).Error) })
	return config
}

func TestCheckDatabaseExist(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			config := isolatedDatabaseConfig(t, dialect)
			exists, err := checkDatabaseExist(config)
			require.NoError(t, err)
			require.False(t, exists)
			require.NoError(t, createDatabase(config, &gorm.Config{}))
			exists, err = checkDatabaseExist(config)
			require.NoError(t, err)
			require.True(t, exists)
		})
	}
}

func TestDataBaseInit(t *testing.T) {
	for _, dialect := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(dialect, func(t *testing.T) {
			config := isolatedDatabaseConfig(t, dialect)
			require.NoError(t, createDatabase(config, &gorm.Config{}))
			db := openTestDatabase(t, config)
			require.NoError(t, DataBaseInit(config, db))
			var roles, grants []string
			require.NoError(t, db.Table("role").Pluck("name", &roles).Error)
			require.ElementsMatch(t, []string{"Admin", "ZT-maintainer", "员工只读"}, roles)
			require.NoError(t, db.Table("role_operation").Distinct().Pluck("role_name", &grants).Error)
			require.ElementsMatch(t, []string{"ZT-maintainer", "员工只读"}, grants)
			var roots int64
			require.NoError(t, db.Table("users").Where("username = ?", "root").Count(&roots).Error)
			require.EqualValues(t, 1, roots)
			var operations int64
			require.NoError(t, db.Table("role_operation").Count(&operations).Error)
			require.Greater(t, operations, int64(0))
			var team InitUserGroup
			require.NoError(t, db.First(&team, 1).Error)
			require.Equal(t, "默认团队", team.Name)
			var groupName string
			require.NoError(t, db.Table("busi_group").Select("name").Where("id = ?", 1).Row().Scan(&groupName))
			require.Equal(t, "默认业务组", groupName)
			var membership InitUserGroupMember
			require.NoError(t, db.Where("group_id = ? AND user_id = ?", 1, 1).First(&membership).Error)
			var grant InitBusiGroupMember
			require.NoError(t, db.Where("busi_group_id = ? AND user_group_id = ?", 1, 1).First(&grant).Error)
			require.Equal(t, "rw", grant.PermFlag)
			var staff InitUserGroup
			require.NoError(t, db.Where("name = ?", "员工团队").First(&staff).Error)
			require.NotEqual(t, team.ID, staff.ID)
			var bindings []InitBusiGroupMember
			require.NoError(t, db.Where("user_group_id = ?", staff.ID).Find(&bindings).Error)
			require.Len(t, bindings, 1)
			require.EqualValues(t, 1, bindings[0].BusiGroupID)
			require.Equal(t, "ro", bindings[0].PermFlag)
			operationsByRole := func(role string) []string {
				t.Helper()
				var result []string
				require.NoError(t, db.Table("role_operation").Where("role_name = ?", role).Pluck("operation", &result).Error)
				return result
			}
			business, err := cconf.MaintainerOperations()
			require.NoError(t, err)
			require.ElementsMatch(t, slices.Collect(maps.Keys(business)), operationsByRole(cconf.MaintainerRole))
			// A stock site that already applied the earlier operation splits
			// should converge to the new-install catalog on the next upgrade.
			withLegacySettings(t, db)
			require.NoError(t, db.Where("ckey = ?", "n9e.role-operations.v4").Delete(&InitConfig{}).Error)
			require.NoError(t, SeedMaintainer(db))
			require.ElementsMatch(t, slices.Collect(maps.Keys(business)), operationsByRole(cconf.MaintainerRole))
			reads := operationsByRole(cconf.EmployeeRole)
			require.ElementsMatch(t, cconf.EmployeeOperations(), reads)
			for _, op := range []string{"/targets", "/archives", "/ops/knowledge", "/nightingale-ai", "/alert-cur-events", "/targets/cmdb", "/components", "/dashboards", "/datasources", "/event-pipelines-executions"} {
				require.Contains(t, reads, op)
			}
			for _, op := range []string{"/users", "/roles", "/system/site-settings", "/archives/add", "/archives/download", "/archives/export", "/ops/cases/execute", "/remote-access/terminal", "/targets/cmdb/put"} {
				require.NotContains(t, reads, op)
			}
			if dialect == "postgres" {
				// Explicit seed IDs must not collide with the first real user/group.
				for _, statement := range []string{
					"INSERT INTO users(username,nickname,roles) VALUES('next-user','Next user','员工只读') RETURNING id",
					"INSERT INTO user_group(name) VALUES('next-team') RETURNING id",
					"INSERT INTO busi_group(name) VALUES('next-business') RETURNING id",
				} {
					var id int64
					require.NoError(t, db.Raw(statement).Scan(&id).Error)
					require.Greater(t, id, int64(1))
				}
			}
		})
	}
}

// Exercise the manual upgrade independently of GORM AutoMigrate. Old installations
// already have the two tables and may have applied a subset of the new columns.
func TestMySQLManagedSiteUpgrade(t *testing.T) {
	cfg := isolatedDatabaseConfig(t, "mysql")
	require.NoError(t, createDatabase(cfg, &gorm.Config{}))
	dsn, err := mysqlDriver.ParseDSN(cfg.DSN)
	require.NoError(t, err)
	dsn.MultiStatements = true
	cfg.DSN = dsn.FormatDSN()
	db := openTestDatabase(t, cfg)
	script, err := os.ReadFile("../../docker/migratesql/migrate.sql")
	require.NoError(t, err)
	_, section, ok := strings.Cut(string(script), "-- V1.7 managed site access.")
	require.True(t, ok)
	migration, _, ok := strings.Cut(section, "-- End V1.7 managed site access.")
	require.True(t, ok)
	require.NoError(t, db.Exec("CREATE TABLE site_access_user(local_id BIGINT PRIMARY KEY, `generated` BOOLEAN, group_id BIGINT);"+
		"INSERT INTO site_access_user VALUES (1,TRUE,21),(2,FALSE,0),(3,TRUE,0);"+
		"CREATE TABLE site_access_audit(id BIGINT PRIMARY KEY, operation VARCHAR(191));"+
		"INSERT INTO site_access_audit VALUES (42,'/targets')").Error)
	// A module upgrade can run before the core user schema is ready.
	require.NoError(t, db.Exec(migration).Error)
	require.NoError(t, db.Exec("CREATE TABLE users(id BIGINT PRIMARY KEY)").Error)
	require.NoError(t, db.Exec(migration).Error)
	require.NoError(t, db.Exec("ALTER TABLE users ADD COLUMN belong VARCHAR(100);"+
		"INSERT INTO users VALUES (1,'v17-control'),(2,'v17-control'),(3,'oidc'),(4,'oidc')").Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, db.Exec(migration).Error)
		var n int64
		require.NoError(t, db.Table("site_access_user").Where("local_id=1 AND group_id=21 AND local_web=FALSE AND web_preset_pending=FALSE AND channel_only=FALSE AND default_team_id=0 AND default_team_suspended=FALSE").Count(&n).Error)
		require.EqualValues(t, 1, n)
		require.NoError(t, db.Table("site_access_audit").Where("id=42 AND operation='/targets' AND local_user_id=0 AND grant_id='' AND grant_version=0 AND method='' AND resource=''").Count(&n).Error)
		require.EqualValues(t, 1, n)
		var sources []string
		require.NoError(t, db.Table("users").Order("id").Pluck("belong", &sources).Error)
		require.Equal(t, []string{"OIDC", "v17-control", "OIDC", "oidc"}, sources)
	}
}
