package collection

import (
	"encoding/json"
	"strings"

	"github.com/ccfos/nightingale/v6/models"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// The editor uses this provenance to disambiguate identical expressions.
// Evaluation always uses the independent rule's own PromQL and schedule.
func setAlertSource(config any, doc templateDocument, source models.BuiltinPayload) bool {
	if doc.Catalog == nil || doc.Profile == nil || doc.Profile.ComponentID == 0 {
		return false
	}
	q := singleAlertQuery(config)
	if q == nil {
		return false
	}
	ref := map[string]any{"component_id": doc.Profile.ComponentID, "version": doc.Catalog.Version, "rule_id": source.ID}
	if source.MetricCondition != nil {
		ref["standard_code"] = source.MetricCondition.Code
	}
	q["collection_source"] = ref
	return true
}

func singleAlertQuery(config any) map[string]any {
	cfg, _ := config.(map[string]any)
	queries, _ := cfg["queries"].([]any)
	if cfg["version"] != "v1" || len(queries) != 1 {
		return nil
	}
	q, _ := queries[0].(map[string]any)
	if text, _ := q["prom_ql"].(string); text == "" || q["var_enabled"] == true {
		return nil
	}
	return q
}

// Match the pinned release and exact scoped expression. Never infer ownership
// from a name or update an independently edited or already associated query.
func (s *Store) migrateAlertSources(tx *gorm.DB) error {
	const action = "collection_alert_sources_v1"
	var done int64
	if err := tx.Model(&models.MonitorAudit{}).Where("action = ?", action).Count(&done).Error; err != nil || done > 0 {
		return err
	}
	var devices []models.MonitorDevice
	if err := tx.Where("deleted = ?", false).Order("id").Find(&devices).Error; err != nil {
		return err
	}
	updated := 0
	for _, d := range devices {
		state, err := deviceProfileState(d)
		if err != nil || len(state.Rules) == 0 {
			continue
		}
		doc, err := loadTemplate(tx, d.TemplateVersionID)
		if err != nil {
			return err
		}
		if doc.Catalog == nil || doc.Profile == nil {
			continue
		}
		for _, ref := range state.Rules {
			source := resourceSource(doc.Profile.Alerts, ref.SourceID, ref.Name)
			if source == nil || ref.SourceID == 0 || ref.SourceID != source.ID {
				continue
			}
			var original models.AlertRule
			if json.Unmarshal([]byte(source.Content), &original) != nil {
				continue
			}
			expr, _ := singleAlertQuery(original.RuleConfigJson)["prom_ql"].(string)
			scoped, err := scopeExpression(expr, d)
			if err != nil || scoped == "" || !strings.Contains(scoped, "collection_device_id=") {
				continue
			}
			var rule models.AlertRule
			res := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id", "rule_config").
				Where("id = ? AND group_id = ? AND cate = ? AND create_by = ? AND update_by = ?", ref.ID, d.GroupID, "prometheus", "collection", "collection").Find(&rule)
			if res.Error != nil {
				return res.Error
			}
			if res.RowsAffected == 0 {
				continue
			}
			var cfg map[string]any
			dec := json.NewDecoder(strings.NewReader(rule.RuleConfig))
			dec.UseNumber()
			if !json.Valid([]byte(rule.RuleConfig)) || dec.Decode(&cfg) != nil {
				continue
			}
			q := singleAlertQuery(cfg)
			if _, exists := q["collection_source"]; exists || q["prom_ql"] != scoped || !setAlertSource(cfg, doc, *source) {
				continue
			}
			if err := tx.Model(&rule).UpdateColumn("rule_config", string(canonical(cfg))).Error; err != nil {
				return err
			}
			updated++
		}
	}
	return s.audit(tx, Scope{}, 0, "catalog", action, "", map[string]int{"updated": updated})
}
