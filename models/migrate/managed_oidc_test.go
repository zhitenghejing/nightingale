package migrate

import (
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

func TestMigrateManagedOIDCSource(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { _ = pool.Close() })
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.SiteAccessUser{}, &models.UserGroupMember{}))
	users := []models.User{
		{Id: 1, Username: "root", Roles: "Admin"},
		{Id: 2, Username: "ZT_wangwu", Belong: "v17-control", Roles: "Custom", CreateBy: "v17-control", UpdateBy: "root", UpdateAt: 123},
		{Id: 3, Username: "v17_employee", Belong: "v17-control", Disabled: 1},
		{Id: 4, Username: "ordinary", Belong: "oidc", Roles: "Guest"},
		{Id: 5, Username: "linked", Belong: "v17-control"},
		{Id: 6, Username: "unmapped", Belong: "v17-control"},
		{Id: 7, Username: "v17_engineer", Belong: "v17-control", Roles: "v17-maintainer"},
		{Id: 8, Username: "mobile_customer", Belong: "oidc"},
	}
	links := []models.SiteAccessUser{
		{PersonID: "engineer", LocalID: 2, Generated: true, LocalWeb: true, DefaultTeamID: 1},
		{PersonID: "employee", LocalID: 3, Generated: true},
		{PersonID: "existing", LocalID: 5, Generated: false},
		{PersonID: "legacy", LocalID: 7, Generated: true, GroupID: 4},
		{PersonID: "customer", LocalID: 8, Generated: true},
	}
	membership := models.UserGroupMember{GroupId: 1, UserId: 2}
	require.NoError(t, db.Create(&users).Error)
	require.NoError(t, db.Create(&links).Error)
	require.NoError(t, db.Create(&membership).Error)
	for i := 0; i < 2; i++ {
		require.NoError(t, migrateManagedOIDCSource(db))
	}
	var got []models.User
	require.NoError(t, db.Order("id").Find(&got).Error)
	users[1].Belong, users[2].Belong, users[6].Belong = "OIDC", "OIDC", "OIDC"
	users[7].Belong = "OIDC"
	require.Equal(t, users, got)
	var mapped []models.SiteAccessUser
	require.NoError(t, db.Order("local_id").Find(&mapped).Error)
	require.Equal(t, links, mapped)
	var members []models.UserGroupMember
	require.NoError(t, db.Find(&members).Error)
	require.Equal(t, []models.UserGroupMember{membership}, members)
}
