package models

import (
	"testing"

	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
)

// Replace the old manual permission-insertion script against a fixed MySQL DB
// with a test of the real binding operation and its repeatability.
func TestRoleOperationBindIsIdempotent(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&RoleOperation{}))
	c := &ctx.Context{DB: db, IsCenter: true}
	ops := []string{"/alert-mutes/put", "/log/index-patterns", "/help/variable-configs", "/ibex-settings"}
	for i := 0; i < 2; i++ {
		require.NoError(t, RoleOperationBind(c, "Standard", ops))
		got, err := OperationsOfRole(c, []string{"Standard"})
		require.NoError(t, err)
		require.ElementsMatch(t, ops, got)
		var count int64
		require.NoError(t, db.Model(&RoleOperation{}).Count(&count).Error)
		require.EqualValues(t, len(ops), count)
	}
}

func TestRoleDefinitionNeverTransfersOrOrphansGrants(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, sqlDB.Close()) })
	require.NoError(t, db.AutoMigrate(&Role{}, &RoleOperation{}, &User{}))
	c := &ctx.Context{DB: db, IsCenter: true}
	r := &Role{Name: "desk"}
	require.NoError(t, r.Add(c))
	require.NoError(t, r.BindOperations(c, []string{"/archives"}))
	user := &User{Username: "someone", Roles: "Standard desk"}
	require.NoError(t, db.Create(user).Error)
	require.Error(t, r.Del(c))
	require.Error(t, r.UpdateDefinition(c, "new-name", ""))
	require.NoError(t, db.Model(user).Update("roles", "Standard").Error)
	require.NoError(t, r.UpdateDefinition(c, "new-name", "note"))
	require.Error(t, r.BindOperations(c, nil))
	r.Name = "new-name"
	ops, err := OperationsOfRole(c, []string{r.Name})
	require.NoError(t, err)
	require.Equal(t, []string{"/archives"}, ops)
	require.NoError(t, r.Del(c))
	require.Error(t, r.BindOperations(c, []string{"/archives/add"}))
	require.NoError(t, (&Role{Name: "new-name"}).Add(c))
	ops, err = OperationsOfRole(c, []string{"new-name"})
	require.NoError(t, err)
	require.Empty(t, ops)
}
