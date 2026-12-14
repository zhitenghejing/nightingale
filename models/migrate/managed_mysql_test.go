package migrate

import (
	"database/sql"
	"fmt"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/internal/testenv"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/ormx"
	"github.com/go-sql-driver/mysql"
	"github.com/stretchr/testify/require"
)

// Exercise the Center startup path, including an upgrade from an existing
// identity table. A second migration must preserve named unique indexes.
func TestManagedMySQLUpgradeAndRestart(t *testing.T) {
	cfg, err := mysql.ParseDSN(testenv.Require(t, "N9E_TEST_MYSQL_DSN"))
	require.NoError(t, err)
	cfg.DBName = ""
	admin, err := sql.Open("mysql", cfg.FormatDSN())
	require.NoError(t, err)
	defer admin.Close()
	name := fmt.Sprintf("n9e_test_identity_%d", time.Now().UnixNano())
	_, err = admin.Exec("CREATE DATABASE " + name)
	require.NoError(t, err)
	defer func() {
		_, err := admin.Exec("DROP DATABASE " + name)
		require.NoError(t, err)
	}()

	cfg.DBName = name
	db, err := ormx.New(ormx.DBConfig{DBType: "mysql", DSN: cfg.FormatDSN(), MaxIdleConns: 2, MaxOpenConns: 6, MaxLifetime: 60})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	defer pool.Close()

	require.NoError(t, MigrateChecked(db))
	link := models.SiteAccessUser{PersonID: "old-engineer", Issuer: "issuer", Subject: "subject", LocalID: 42, GroupID: 21, Generated: true}
	require.NoError(t, db.Create(&link).Error)
	require.NoError(t, db.Migrator().DropColumn(&models.SiteAccessUser{}, "ChannelOnly"))
	for i := 0; i < 2; i++ {
		require.NoError(t, MigrateChecked(db))
		require.True(t, db.Migrator().HasColumn(&models.SiteAccessUser{}, "ChannelOnly"))
		var got models.SiteAccessUser
		require.NoError(t, db.First(&got, "person_id = ?", link.PersonID).Error)
		require.Equal(t, link, got)
	}
	link.PersonID, link.Subject = "another-engineer", "another-subject"
	var duplicate *mysql.MySQLError
	require.ErrorAs(t, db.Create(&link).Error, &duplicate)
	require.EqualValues(t, 1062, duplicate.Number)
}
