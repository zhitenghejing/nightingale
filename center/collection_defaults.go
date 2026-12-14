package center

import (
	"slices"
	"time"

	"github.com/ccfos/nightingale/v6/center/cconf"
	"github.com/ccfos/nightingale/v6/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// An old deployment can keep mounting the original Enable=false file read-only.
// Remember that default across restarts until an explicit configuration takes
// over. Never reinterpret a later false as the old default after that point.
func resolveCollectionDefaults(db *gorm.DB, cfg *cconf.CollectionConfig) error {
	const legacy = "collection_default_enabled_v1"
	const configured = "collection_configured_v1"
	var markers []string
	if err := db.Model(&models.MonitorAudit{}).Where("id IN ?", []string{legacy, configured}).Pluck("id", &markers).Error; err != nil {
		return err
	}
	if cfg.ManagementDisabled {
		cfg.Enable = false
	}
	if slices.Contains(markers, configured) {
		return nil
	}

	marker := configured
	if !cfg.Enable && !cfg.ManagementDisabled {
		marker = legacy
		cfg.Enable = true
		// Migrating the UI must not activate a previously dormant provider.
		cfg.ProviderEnable = false
	}
	if slices.Contains(markers, marker) {
		return nil
	}
	// Deterministic IDs keep concurrent Center startups idempotent.
	entry := models.MonitorAudit{ID: marker, ObjectID: "collection", Action: marker,
		Detail: "{}", CreatedAt: time.Now().Unix()}
	return db.Clauses(clause.OnConflict{DoNothing: true}).Create(&entry).Error
}
