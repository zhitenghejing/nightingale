package collection

import (
	"fmt"

	"github.com/ccfos/nightingale/v6/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const linuxARMSNMPIdent = "linux_arm_snmp"
const linuxARMAgentIdent = "linux_arm_categraf"
const linuxX86AgentIdent = "linux_x86_categraf"

// Only migrate original, untouched installer rows. Never infer ownership from
// a display name: the same name can represent a customer's own template.
func (s *Store) migrateHostCatalog(tx *gorm.DB, target builtinCatalogTemplate) error {
	const action = "host_catalog_unified_v1"
	var done int64
	if err := tx.Model(&models.MonitorAudit{}).Where("action = ?", action).Count(&done).Error; err != nil || done != 0 {
		return err
	}
	parent := seedCategoryID(seedCategoryID("", "主机系统"), "Linux")
	updated := 0
	for _, arch := range []string{"ARM", "X86"} {
		leaf := seedCategoryID(parent, arch)
		var category models.MonitorCategory
		lookup := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(
			"id = ? AND parent_id = ? AND name = ? AND record_version = 1 AND disabled = ? AND sort = 0", leaf, parent, arch, false).Find(&category)
		if lookup.Error != nil {
			return lookup.Error
		}
		if lookup.RowsAffected == 0 {
			continue
		}
		path, err := categoryPath(tx, leaf)
		if err != nil {
			return err
		}
		if path[0] != "主机系统" || path[1] != "Linux" {
			continue
		}
		var rows []models.MonitorCatalog
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Where(
			"category_id = ? AND record_version = 1 AND disabled = ? AND deleted = ?", leaf, false, false).Order("component_id").Find(&rows).Error; err != nil {
			return err
		}
		changed := false
		for _, row := range rows {
			var component models.BuiltinComponent
			if err := tx.Select("id,ident").Where("id = ?", row.ComponentID).Find(&component).Error; err != nil {
				return err
			}
			var installed int64
			if err := tx.Model(&models.MonitorAudit{}).Where("object_id = ? AND action = ?", fmt.Sprintf("catalog:%d", row.ComponentID), "builtin_catalog_installed").Count(&installed).Error; err != nil {
				return err
			}
			if installed == 0 {
				continue
			}
			switch component.Ident {
			case linuxX86SNMPIdent:
				if arch != "X86" || row.Name != target.name {
					continue
				}
				dst, err := seedCategory(tx, target.path)
				if err != nil {
					return err
				}
				var conflict int64
				if err := tx.Model(&models.MonitorCatalog{}).Where("category_id = ? AND name = ?", dst, row.Name).Count(&conflict).Error; err != nil {
					return err
				}
				if conflict != 0 {
					continue
				}
				definition, err := target.definition()
				if err != nil {
					return err
				}
				if err := validateCatalogDefinition(definition, true); err != nil {
					return err
				}
				row.CategoryID = dst
				if err := prepareBuiltinRelease(tx, &row, target, definition); err != nil {
					return err
				}
			case linuxARMSNMPIdent, linuxARMAgentIdent, linuxX86AgentIdent:
				used, err := catalogReferenced(tx, row.ComponentID)
				if err != nil {
					return err
				}
				if used {
					continue
				}
				row.Deleted, row.Disabled = true, true
			default:
				continue
			}
			row.RecordVersion++
			if err := tx.Save(&row).Error; err != nil {
				return err
			}
			updated++
			changed = true
		}
		if changed {
			var remaining int64
			if err := tx.Model(&models.MonitorCatalog{}).Where("category_id = ? AND deleted = ?", leaf, false).Count(&remaining).Error; err != nil {
				return err
			}
			if remaining == 0 {
				if err := tx.Delete(&category).Error; err != nil {
					return err
				}
			}
		}
	}
	return s.audit(tx, Scope{}, 0, "catalog", action, "", map[string]int{"updated": updated})
}
