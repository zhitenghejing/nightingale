package models

import (
	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/toolkits/pkg/slice"
	"gorm.io/gorm"
)

type RoleOperation struct {
	RoleName  string
	Operation string
}

func (RoleOperation) TableName() string {
	return "role_operation"
}

func RoleHasOperation(ctx *ctx.Context, roles []string, operation string) (bool, error) {
	if len(roles) == 0 {
		return false, nil
	}

	return Exists(DB(ctx).Model(&RoleOperation{}).Where("operation = ? and role_name in ?", operation, roles))
}

func OperationsOfRole(ctx *ctx.Context, roles []string) ([]string, error) {
	session := DB(ctx).Model(&RoleOperation{}).Select("distinct(operation) as operation")

	if !slice.ContainsString(roles, AdminRole) {
		session = session.Where("role_name in ?", roles)
	}

	var ret []string
	err := session.Pluck("operation", &ret).Error
	return ret, err
}

func RoleOperationBind(ctx *ctx.Context, roleName string, operation []string) error {
	return DB(ctx).Transaction(func(tx *gorm.DB) error { return replaceRoleOperations(tx, roleName, operation) })
}

// BindOperations serializes UI writes with role renames and deletes.
func (r *Role) BindOperations(ctx *ctx.Context, operations []string) error {
	return r.withLockedRole(ctx, func(tx *gorm.DB) error { return replaceRoleOperations(tx, r.Name, operations) })
}

func replaceRoleOperations(tx *gorm.DB, name string, operations []string) error {
	if err := tx.Where("role_name = ?", name).Delete(&RoleOperation{}).Error; err != nil {
		return err
	}
	if len(operations) == 0 {
		return nil
	}
	ops := make([]RoleOperation, 0, len(operations))
	for _, op := range operations {
		ops = append(ops, RoleOperation{RoleName: name, Operation: op})
	}
	return tx.Create(&ops).Error
}
