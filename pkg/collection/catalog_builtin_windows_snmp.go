package collection

import (
	"encoding/json"

	"github.com/ccfos/nightingale/v6/integrations"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/pelletier/go-toml/v2"
)

const windowsSNMPIdent = "template_35634794e1624c6caa0c84788f467977"
const windowsSNMPLogo = "/api/n9e/integrations/icon/Windows_SNMP/windows.png"

// Rebuild the Windows clone from the same shipped resources without depending
// on import order, mutable native rows or IDs from the source database.
func windowsSNMP() (CatalogDefinition, error) {
	read := integrations.WindowsSNMP.ReadFile
	readme, err := read("Windows_SNMP/markdown/README.md")
	if err != nil {
		return CatalogDefinition{}, err
	}
	pack := &ProfileDefinition{Name: "SNMP采集", Readme: string(readme)}
	cfg, err := collectionFromReadme(pack.Readme)
	if err != nil {
		return CatalogDefinition{}, err
	}
	config, err := toml.Marshal(cfg)
	if err != nil {
		return CatalogDefinition{}, err
	}
	metrics, err := read("Windows_SNMP/metrics/categraf.json")
	if err != nil {
		return CatalogDefinition{}, err
	}
	if err := json.Unmarshal(metrics, &pack.Metrics); err != nil {
		return CatalogDefinition{}, err
	}
	board, err := read("Windows_SNMP/dashboards/overview.json")
	if err != nil {
		return CatalogDefinition{}, err
	}
	rules, err := read("Windows_SNMP/alerts/default.json")
	if err != nil {
		return CatalogDefinition{}, err
	}
	var alerts []json.RawMessage
	if err := json.Unmarshal(rules, &alerts); err != nil {
		return CatalogDefinition{}, err
	}
	payload := func(kind string, raw []byte) (models.BuiltinPayload, error) {
		var meta struct {
			Name string `json:"name"`
			UUID int64  `json:"uuid"`
		}
		if err := json.Unmarshal(raw, &meta); err != nil {
			return models.BuiltinPayload{}, err
		}
		return models.BuiltinPayload{Type: kind, UUID: meta.UUID, Name: meta.Name, Content: string(raw)}, nil
	}
	dashboard, err := payload("dashboard", board)
	if err != nil {
		return CatalogDefinition{}, err
	}
	pack.Dashboards = []models.BuiltinPayload{dashboard}
	for _, raw := range alerts {
		alert, err := payload("alert", raw)
		if err != nil {
			return CatalogDefinition{}, err
		}
		alert.Cate = "default"
		pack.Alerts = append(pack.Alerts, alert)
	}
	return CatalogDefinition{Reachability: "icmp", Adapter: "snmp_v2c", Config: string(config),
		Fields: defaultDeviceFields(), Notification: "events_only", Pack: pack}, nil
}
