package ormx

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/toolkits/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// SeedMaintainer adds the preset once without resetting site-owned permissions.
func SeedMaintainer(db *gorm.DB) error {
	if !db.Migrator().HasTable(&InitRole{}) || !db.Migrator().HasTable(&InitRoleOperation{}) {
		return nil
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Serialize first-time seeding across Center instances, including installs
		// whose legacy Go initializer did not set a unique role-name index.
		var admin InitRole
		err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&admin, "name = ?", "Admin").Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil
		}
		if err != nil {
			return err
		}
		var current InitRole
		err = tx.First(&current, "name = ?", cconf.MaintainerRole).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if current.ID == 0 {
			ops, err := cconf.MaintainerOperations()
			if err != nil {
				return err
			}
			names := make([]string, 0, len(ops))
			for op := range ops {
				names = append(names, op)
			}
			if err := createSiteRole(tx, cconf.MaintainerRole, "Site maintenance", names); err != nil {
				return err
			}
		}
		if err := upgradeStockOperationsOnce(tx); err != nil {
			return err
		}
		return seedEmployee(tx)
	})
}

func createSiteRole(tx *gorm.DB, name, note string, operations []string) error {
	if err := tx.Create(&InitRole{Name: name, Note: note}).Error; err != nil {
		return err
	}
	sort.Strings(operations)
	entries := make([]InitRoleOperation, 0, len(operations))
	for _, op := range operations {
		entries = append(entries, InitRoleOperation{RoleName: name, Operation: op})
	}
	return tx.Create(&entries).Error
}

// The role, team marker and initial binding are a single installation. Never
// take over a same-named team or restore ACLs removed by a site administrator.
func seedEmployee(tx *gorm.DB) error {
	for _, table := range []any{&InitUserGroup{}, &InitBusiGroup{}, &InitBusiGroupMember{}} {
		if !tx.Migrator().HasTable(table) {
			return nil
		}
	}
	var count int64
	if err := tx.Model(&InitRole{}).Where("name = ?", cconf.EmployeeRole).Count(&count).Error; err != nil || count > 0 {
		return err
	}
	if err := tx.Model(&InitUserGroup{}).Where("name = ? OR create_by = ?", cconf.EmployeeTeam, cconf.EmployeeTeamOwner).Count(&count).Error; err != nil {
		return err
	}
	if count != 0 {
		logger.Warningf("employee onboarding requires a distinct, system-created employee team; existing team left unchanged")
		return nil
	}
	if err := tx.Model(&InitBusiGroup{}).Where("id = ?", 1).Count(&count).Error; err != nil {
		return err
	}
	hasDefault := count == 1
	// An older installation may have removed a role without clearing its
	// grants. Never attach those operations to the employee preset.
	if err := tx.Model(&InitRoleOperation{}).Where("role_name = ?", cconf.EmployeeRole).Count(&count).Error; err != nil || count != 0 {
		return err
	}
	if err := createSiteRole(tx, cconf.EmployeeRole, "员工默认业务查看权限", cconf.EmployeeOperations()); err != nil {
		return err
	}
	now := time.Now().Unix()
	team := InitUserGroup{Name: cconf.EmployeeTeam, CreateBy: cconf.EmployeeTeamOwner, UpdateBy: "root", CreateAt: now, UpdateAt: now}
	if err := tx.Create(&team).Error; err != nil {
		return err
	}
	if !hasDefault {
		return nil
	}
	return tx.Create(&InitBusiGroupMember{UserGroupID: int64(team.ID), BusiGroupID: 1, PermFlag: "ro"}).Error
}

// The original shipped checkboxes split into these individually grantable
// actions. This fixed list must not absorb privileges added by later releases.
var splitBusinessOperations = []string{
	"/alert-aggr-views/put", "/alert-rules/test", "/archives/download",
	"/archives/finalize", "/archives/print", "/archives/restore",
	"/archives/upload", "/collection/probe", "/components/publish",
	"/dashboards/share", "/datasources/del", "/event-pipelines-executions",
	"/metric-views/put", "/notification-channels/test", "/notification-rules/test",
	"/ops/cases/add", "/ops/cases/approve", "/ops/cases/policy",
	"/ops/knowledge/add", "/ops/knowledge/export", "/ops/knowledge/import",
	"/ops/knowledge/retry", "/ops/knowledge/withdraw", "/saved-views/put",
	"/targets/cmdb/purge", "/targets/cmdb/restore", "/targets/topology/del",
	"/targets/topology/download",
}

var splitListOperations = []string{
	"/alert-his-events/export",
	"/alert-mutes/test",
	"/alert-rules/export",
	"/alert-rules/import",
	"/alert-subscribes/test",
	"/builtin-metrics/export",
	"/components/export",
	"/dashboards/export",
	"/event-pipelines/export",
	"/notification-channels/export",
	"/recording-rules/export",
}

type roleUpgrade struct {
	name, hash string
	additions  []string
	removals   []string
}

// Serialize on the Admin row. Mark every step, including a no-op, so a later
// manual change that happens to match an older preset cannot restore grants.
func upgradeStockOperationsOnce(tx *gorm.DB) error {
	old := []roleUpgrade{
		{name: cconf.MaintainerRole, hash: "3b90edeeaf4146341e2e7ea7cf52519e9a4c1bfaf5297bd04bee4b5d5c1ac64d", additions: splitBusinessOperations},
		{name: "Guest", hash: "4927323b66854c02e04b2ef0182975a80f6fb7faf54180b2810bb19efa707310", additions: []string{"/site-data/query"}},
		{name: "Standard", hash: "0746443b324021eae6d69d0f9e2a7d1013a8d9b70939795dc0d494e18b12e324", additions: []string{"/site-data/query"}},
	}

	// Some installations already applied the first split while their
	// employee onboarding state was still being configured.
	lists := []roleUpgrade{{name: cconf.MaintainerRole, hash: "e8a2dd69eb5321559cf1e40271a2ebb80d74dde74b28eb11c1db7ae2a8c2d7cb", additions: splitListOperations}}
	// Only the unmodified previous preset included this server-local settings
	// grant by default. Leave site-owned selections intact.
	settings := []roleUpgrade{{
		name:     cconf.MaintainerRole,
		hash:     "1ffab448f23d2aec23bccb4d6356f39aa910f9664e556f43f2382f6ec90c71be",
		removals: []string{"/help/notification-settings"},
	}}
	var count int64
	if !tx.Migrator().HasTable(&InitConfig{}) {
		if err := tx.Model(&InitRole{}).Where("name = ?", cconf.EmployeeRole).Count(&count).Error; err != nil || count != 0 {
			return err
		}
		return upgradeStockOperations(tx, slices.Concat(old, lists, settings))
	}
	for _, step := range []struct {
		key     string
		presets []roleUpgrade
	}{
		{"n9e.role-operations.v2", old},
		{"n9e.role-operations.v3", lists},
		{"n9e.role-operations.v4", settings},
	} {
		if err := tx.Table("configs").Where("ckey = ?", step.key).Count(&count).Error; err != nil {
			return err
		}
		if count != 0 {
			continue
		}
		if err := upgradeStockOperations(tx, step.presets); err != nil {
			return err
		}
		if err := tx.Table("configs").Create(map[string]any{"ckey": step.key, "cval": "1", "create_at": time.Now().Unix(), "create_by": "system"}).Error; err != nil {
			return err
		}
	}
	return nil
}

// Only a complete match of the original sorted keys qualifies for an upgrade.
// A missing or extra grant, including a cleared role, is a local customization.
func upgradeStockOperations(tx *gorm.DB, upgrades []roleUpgrade) error {
	for _, preset := range upgrades {
		match, err := matchesStockOperations(tx, preset.name, preset.hash)
		if err != nil {
			return err
		}
		if !match {
			continue
		}
		if len(preset.removals) != 0 {
			if err := tx.Where("role_name = ? AND operation IN ?", preset.name, preset.removals).Delete(&InitRoleOperation{}).Error; err != nil {
				return err
			}
		}
		if len(preset.additions) == 0 {
			continue
		}
		additions := make([]InitRoleOperation, 0, len(preset.additions))
		for _, op := range preset.additions {
			additions = append(additions, InitRoleOperation{RoleName: preset.name, Operation: op})
		}
		if err := tx.Create(&additions).Error; err != nil {
			return err
		}
	}
	return nil
}

func matchesStockOperations(tx *gorm.DB, name, hash string) (bool, error) {
	var current []string
	if err := tx.Model(&InitRoleOperation{}).Where("role_name = ?", name).Pluck("operation", &current).Error; err != nil {
		return false, err
	}
	sort.Strings(current)
	return fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(current, "\n")))) == hash, nil
}
