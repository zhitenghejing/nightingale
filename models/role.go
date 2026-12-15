package models

import (
	"slices"
	"strings"

	"github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/pkg/errors"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

type Role struct {
	Id   int64  `json:"id" gorm:"primaryKey"`
	Name string `json:"name"`
	Note string `json:"note"`
}

func (Role) TableName() string {
	return "role"
}

func RoleGets(ctx *ctx.Context, where string, args ...interface{}) ([]Role, error) {
	var objs []Role
	err := DB(ctx).Where(where, args...).Find(&objs).Error
	if err != nil {
		return nil, errors.WithMessage(err, "failed to query roles")
	}
	return objs, nil
}

func RoleGetsAll(ctx *ctx.Context) ([]Role, error) {
	return RoleGets(ctx, "")
}

// 增加角色
func (r *Role) Add(ctx *ctx.Context) error {
	role, err := RoleGet(ctx, "name = ?", r.Name)
	if err != nil {
		return errors.WithMessage(err, "failed to query user")
	}

	if role != nil {
		return errors.New("role name already exists")
	}

	return DB(ctx).Transaction(func(tx *gorm.DB) error {
		if err := unusedRoleName(tx, r.Name); err != nil {
			return err
		}
		return tx.Create(r).Error
	})
}

// 删除角色
func (r *Role) Del(ctx *ctx.Context) error {
	return r.withLockedRole(ctx, func(tx *gorm.DB) error {
		if err := roleUnassigned(tx, r.Name); err != nil {
			return err
		}
		if err := tx.Where("role_name = ?", r.Name).Delete(&RoleOperation{}).Error; err != nil {
			return err
		}
		return tx.Delete(r).Error
	})
}

// 更新角色
func (ug *Role) Update(ctx *ctx.Context, selectField interface{}, selectFields ...interface{}) error {
	return DB(ctx).Model(ug).Select(selectField, selectFields...).Updates(ug).Error
}

func RoleGet(ctx *ctx.Context, where string, args ...interface{}) (*Role, error) {
	var lst []*Role
	err := DB(ctx).Where(where, args...).Find(&lst).Error
	if err != nil {
		return nil, err
	}

	if len(lst) == 0 {
		return nil, nil
	}

	return lst[0], nil
}

func RoleCount(ctx *ctx.Context, where string, args ...interface{}) (num int64, err error) {
	return Count(DB(ctx).Model(&Role{}).Where(where, args...))
}

// Role grants and the space-delimited user memberships both reference
// the name. Never let another role inherit stale bindings on name reuse.
func roleUnassigned(tx *gorm.DB, name string) error {
	var values []string
	if err := tx.Model(&User{}).Distinct("roles").Pluck("roles", &values).Error; err != nil {
		return err
	}
	for _, value := range values {
		if slices.Contains(strings.Fields(value), name) {
			return errors.New("role is assigned to users")
		}
	}
	return nil
}

func unusedRoleName(tx *gorm.DB, name string) error {
	if err := roleUnassigned(tx, name); err != nil {
		return err
	}
	exists, err := Exists(tx.Model(&RoleOperation{}).Where("role_name = ?", name))
	if err != nil {
		return err
	}
	if exists {
		return errors.New("role name has existing permissions")
	}
	return nil
}

func (r *Role) withLockedRole(ctx *ctx.Context, apply func(*gorm.DB) error) error {
	return DB(ctx).Transaction(func(tx *gorm.DB) error {
		var current Role
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&current, r.Id).Error; err != nil {
			return err
		}
		if current.Name != r.Name {
			return errors.New("role changed; reload and retry")
		}
		return apply(tx)
	})
}

// UpdateDefinition keeps a role's settings on rename. Require reassignment
// first so an offline or disabled account never inherits an unrelated role.
func (r *Role) UpdateDefinition(ctx *ctx.Context, name, note string) error {
	return r.withLockedRole(ctx, func(tx *gorm.DB) error {
		if name != r.Name {
			if err := roleUnassigned(tx, r.Name); err != nil {
				return err
			}
			if err := unusedRoleName(tx, name); err != nil {
				return err
			}
			if err := tx.Model(&RoleOperation{}).Where("role_name = ?", r.Name).Update("role_name", name).Error; err != nil {
				return err
			}
		}
		return tx.Model(&Role{}).Where("id = ?", r.Id).Updates(map[string]any{"name": name, "note": note}).Error
	})
}
