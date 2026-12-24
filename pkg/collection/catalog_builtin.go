package collection

import (
	_ "embed"
	"encoding/json"
	"fmt"

	"github.com/ccfos/nightingale/v6/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

//go:embed linux_x86_snmp_v2.json
var linuxX86SNMPDefinition []byte

//go:embed linux_snmp_dashboard.toml
var linuxSNMPDashboardTables string

//go:embed linux_ssh_v3.json
var linuxSSHDefinition []byte

const linuxSSHIdent = "template_677956a780f64ca8ae9604cce4a8e23b"
const linuxSSHLogo = "/image/template-logos/ssh.svg"

func linuxSSH() (CatalogDefinition, error) {
	var definition CatalogDefinition
	err := json.Unmarshal(linuxSSHDefinition, &definition)
	return definition, err
}

const linuxX86SNMPIdent = "template_f757dec2151c4da6894ebf9e2f967b62"
const linuxSNMPName = "SNMP采集"
const linuxSNMPLogo = "/api/n9e/integrations/icon/Linux_SNMP/linux.png"
const linuxAgentLogo = "/api/n9e/integrations/icon/Linux/linux.png"

func linuxX86SNMP() (CatalogDefinition, error) {
	var definition CatalogDefinition
	if err := json.Unmarshal(linuxX86SNMPDefinition, &definition); err != nil {
		return definition, err
	}
	definition.Config += linuxSNMPDashboardTables
	definition.Pack.Readme += linuxSNMPDashboardReadme
	return definition, nil
}

type builtinCatalogTemplate struct {
	ident      string
	name       string
	logo       string
	path       []string
	version    int // Zero for a manual onboarding package kept as a draft.
	definition func() (CatalogDefinition, error)
}

// EnsureBuiltinCatalog installs each bundled template once, preserving local
// edits, releases, moves and deletions on subsequent startups.
func (s *Store) EnsureBuiltinCatalog() error {
	linux := []string{"主机系统", "Linux", "x86/ARM"}
	linuxSNMP := builtinCatalogTemplate{linuxX86SNMPIdent, linuxSNMPName, linuxSNMPLogo, linux, 4, linuxX86SNMP}
	templates := []builtinCatalogTemplate{
		{linuxSSHIdent, "SSH采集", linuxSSHLogo, linux, 3, linuxSSH},
		linuxSNMP,
		{iloIdent, "iLO采集", "/image/template-logos/hpe.svg", []string{"机架式服务器", "惠普", "ProLiant"}, 1, iloDefinition},
		{windowsSNMPIdent, "SNMP采集", windowsSNMPLogo, []string{"主机系统", "Windows", "x86"}, 2, windowsSNMP},
	}
	return s.write(func(tx *gorm.DB) error {
		for _, template := range templates {
			if err := s.installBuiltinCatalog(tx, template); err != nil {
				return fmt.Errorf("%s: %w", template.ident, err)
			}
		}
		if err := migrateLinuxSSHLogo(tx); err != nil {
			return err
		}
		if err := s.migrateHostCatalog(tx, linuxSNMP); err != nil {
			return err
		}
		return s.migrateAlertSources(tx)
	})
}

// Only replace the original Linux artwork on an untouched SSH installation.
// The template release and existing device bindings stay unchanged.
func migrateLinuxSSHLogo(tx *gorm.DB) error {
	var component models.BuiltinComponent
	found := tx.Select("id").Where("ident = ? AND logo = ?", linuxSSHIdent, linuxAgentLogo).Limit(1).Find(&component)
	if found.Error != nil || found.RowsAffected == 0 {
		return found.Error
	}
	updated := tx.Model(&models.MonitorCatalog{}).
		Where("component_id = ? AND record_version = 1 AND logo = ? AND deleted = ? AND disabled = ?", component.ID, linuxAgentLogo, false, false).
		Updates(map[string]any{"logo": linuxSSHLogo, "record_version": gorm.Expr("record_version + 1")})
	if updated.Error != nil || updated.RowsAffected == 0 {
		return updated.Error
	}
	return tx.Model(&component).Where("logo = ?", linuxAgentLogo).Update("logo", linuxSSHLogo).Error
}

func (s *Store) installBuiltinCatalog(tx *gorm.DB, template builtinCatalogTemplate) error {
	installed := func() (bool, error) {
		var count int64
		err := tx.Model(&models.BuiltinComponent{}).Where("ident = ?", template.ident).Count(&count).Error
		return count > 0, err
	}
	if exists, err := installed(); exists || err != nil {
		return err
	}

	categoryID, err := seedCategory(tx, template.path)
	if err != nil {
		return err
	}
	// Lock the common leaf so simultaneous bootstraps cannot both install.
	var category models.MonitorCategory
	if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).First(&category, "id = ?", categoryID).Error; err != nil {
		return err
	}
	if exists, err := installed(); exists || err != nil {
		return err
	}
	var count int64
	if err := tx.Model(&models.MonitorCatalog{}).Where("category_id = ? AND name = ?", categoryID, template.name).Count(&count).Error; err != nil || count > 0 {
		return err
	}

	definition, err := template.definition()
	if err != nil {
		return err
	}
	publish := template.version > 0
	if err := validateCatalogDefinition(definition, publish); err != nil {
		return err
	}
	if !publish {
		if err := validatePack(definition.Pack); err != nil {
			return err
		}
	}
	component := models.BuiltinComponent{Ident: template.ident, Logo: template.logo, Readme: definition.Pack.Readme}
	if err := addCatalogComponent(tx, &component); err != nil {
		return err
	}
	row := models.MonitorCatalog{
		ComponentID: component.ID, Name: template.name, Logo: models.MonitorText(template.logo),
		CategoryID: categoryID, RecordVersion: 1,
	}
	if err := prepareBuiltinRelease(tx, &row, template, definition); err != nil {
		return err
	}
	if err := tx.Create(&row).Error; err != nil {
		return err
	}
	return s.audit(tx, Scope{}, 0, fmt.Sprintf("catalog:%d", component.ID), "builtin_catalog_installed", "", map[string]int{"version": template.version})
}

func prepareBuiltinRelease(tx *gorm.DB, row *models.MonitorCatalog, template builtinCatalogTemplate, definition CatalogDefinition) error {
	standardizeMetrics(template.ident, definition.Pack.Metrics)
	definition.Pack.ComponentID = row.ComponentID
	if template.version > 0 {
		doc, err := documentFromDraft(definition, row.ComponentID)
		if err != nil {
			return err
		}
		doc.Catalog = &CatalogRelease{Version: template.version, Taxonomy: TypeBrandModelTaxonomy, CategoryPath: template.path, Definition: definition}
		if err := validatePublishedResources(doc); err != nil {
			return err
		}
		version := catalogVersion(*row, doc, template.version)
		if len(version.Definition) > 2<<20 {
			return bad("template snapshot is too large")
		}
		if err := tx.Create(&version).Error; err != nil {
			return err
		}
		row.PublishedVersionID = version.ID
	}
	row.Draft = models.MonitorText(canonical(definition))
	return nil
}
