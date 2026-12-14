package ormx

import (
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/BurntSushi/toml"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// RetireUnusedRoles runs once at Center startup, after the stock operation
// upgrades and before directory sync. A role can be recreated locally later.
func RetireUnusedRoles(db *gorm.DB, configuredRoles []string, templates map[string]string) error {
	const marker = "n9e.retire-stock-roles.v1"
	for _, table := range []any{&InitRole{}, &InitRoleOperation{}, &InitUser{}, &InitSSOConfig{}, &InitConfig{}} {
		if !db.Migrator().HasTable(table) {
			return nil
		}
	}
	return db.Transaction(func(tx *gorm.DB) error {
		// Share the seed lock between Center instances. Check the marker after
		// taking it, including on a fresh install with no roles to retire.
		lock := clause.Locking{Strength: "UPDATE"}
		var admin InitRole
		if err := tx.Clauses(lock).First(&admin, "name = ?", "Admin").Error; err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return nil
			}
			return err
		}
		var done int64
		if err := tx.Model(&InitConfig{}).Where("ckey = ?", marker).Count(&done).Error; err != nil || done != 0 {
			return err
		}
		var providers []InitSSOConfig
		if err := tx.Clauses(lock).Find(&providers).Error; err != nil {
			return err
		}
		for i := range providers {
			config := &providers[i]
			// Only a byte-for-byte match of a disabled shipped template is ours.
			template, ok := templates[config.Name]
			if !ok || config.UpdateAt != 0 || config.Content != strings.Replace(template, "DefaultRoles = []", "DefaultRoles = ['Standard']", 1) {
				continue
			}
			config.Content = template
			if err := tx.Model(config).Update("content", template).Error; err != nil {
				return err
			}
		}
		var users []string
		if err := tx.Model(&InitUser{}).Distinct("roles").Pluck("roles", &users).Error; err != nil {
			return err
		}
		providerRoles, resolved := loginRoleReferences(providers)
		referenced := make(map[string]bool)
		for _, value := range append(append(users, configuredRoles...), providerRoles...) {
			for _, name := range strings.Fields(value) {
				referenced[strings.ToLower(name)] = true
			}
		}
		for _, preset := range []struct{ name, note, hash string }{
			{"Standard", "Ordinary user role", "fdce0f97920c0809081353c49126fcc7b4832b84140d4126ec9c3bf8a30c1291"},
			{"Guest", "Readonly user role", "31e5ece2a3ccb91776bb17e11c21f17b252e26eb6b8e319e3a462ec3f36f29c4"},
			{"v17-maintainer", "V1.7 GVA-managed remote access", "53f723dc19bce11d3ab866770764569b1b7452acc652123e8437c3015363bff3"},
		} {
			if !resolved || referenced[strings.ToLower(preset.name)] {
				continue
			}
			var roles []InitRole
			if err := tx.Clauses(lock).Where("name = ?", preset.name).Find(&roles).Error; err != nil {
				return err
			}
			if len(roles) != 1 || roles[0].Name != preset.name || roles[0].Note != preset.note {
				continue
			}
			match, err := matchesStockOperations(tx, preset.name, preset.hash)
			if err != nil {
				return err
			}
			if !match {
				continue
			}
			if err := tx.Where("role_name = ?", preset.name).Delete(&InitRoleOperation{}).Error; err != nil {
				return err
			}
			if err := tx.Delete(&roles[0]).Error; err != nil {
				return err
			}
		}
		return tx.Table("configs").Create(map[string]any{"ckey": marker, "cval": "1", "create_at": time.Now().Unix(), "create_by": "system"}).Error
	})
}

// Providers can be disabled today and re-enabled later. Read the same role
// fields in both encodings, including LDAP group mappings. Unresolved or
// extension-specific configurations are not grounds for deleting any role.
func loginRoleReferences(providers []InitSSOConfig) ([]string, bool) {
	var roles []string
	for _, provider := range providers {
		if strings.Contains(provider.Content, "{{") {
			return nil, false
		}
		var cfg struct {
			DefaultRoles    []string `json:"default_roles"`
			RoleTeamMapping []struct{ Roles []string }
		}
		var err error
		switch provider.Name {
		case "LDAP", "CAS", "OAuth2", "OIDC":
			err = toml.Unmarshal([]byte(provider.Content), &cfg)
		case "feishu", "dingtalk":
			err = json.Unmarshal([]byte(provider.Content), &cfg)
		default:
			return nil, false
		}
		if err != nil {
			return nil, false
		}
		roles = append(roles, cfg.DefaultRoles...)
		for _, mapping := range cfg.RoleTeamMapping {
			roles = append(roles, mapping.Roles...)
		}
	}
	return roles, true
}
