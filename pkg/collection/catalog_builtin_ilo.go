package collection

import (
	"fmt"
	"strings"

	"github.com/ccfos/nightingale/v6/models"
)

const (
	iloIdent      = "template_hpe_proliant_ilo"
	iloSystem     = "redfish/v1/Systems/1/"
	iloThermal    = "redfish/v1/Chassis/1/Thermal/"
	iloPower      = "redfish/v1/Chassis/1/Power/"
	iloHealthNote = "（1 正常，2 警告，3 严重）"
)

// Keep the Categraf recipe, dashboard and metric documentation in sync.
// A blank URN means the plugin supplies the metric via its root or disk reader.
type iloMetricSpec struct {
	name, urn, path, title, unit string
	tags                         []iloTag
}

var iloMetrics = []iloMetricSpec{
	{"redfish_up", "", "", "Redfish 服务可达性", "", nil},
	{iloHealth, iloSystem, "Status.Health", "服务器健康状态", "", []iloTag{{"model", "Model"}, {"serial", "SerialNumber"}, {"bios", "BiosVersion"}, {"power_state", "PowerState"}}},
	{"redfish_ilo_cpu_count", iloSystem, "ProcessorSummary.Count", "处理器数量", "", []iloTag{{"model", "ProcessorSummary.Model"}}},
	{"redfish_ilo_cpu_health", iloSystem, "ProcessorSummary.Status.HealthRollup", "处理器健康状态", "", nil},
	{"redfish_ilo_memory_gib", iloSystem, "MemorySummary.TotalSystemMemoryGiB", "内存容量", "GiB", nil},
	{"redfish_ilo_memory_health", iloSystem, "MemorySummary.Status.HealthRollup", "内存健康状态", "", nil},
	{"redfish_ilo_nic_health", iloSystem, "Oem.Hpe.AggregateHealthStatus.Network.Status.Health", "网卡健康状态", "", nil},
	{"redfish_ilo_storage_health", iloSystem, "Oem.Hpe.AggregateHealthStatus.Storage.Status.Health", "存储健康状态", "", nil},
	{"redfish_ilo_array_health", "", "", "阵列控制器健康状态", "", nil},
	{"redfish_ilo_disk_health", "", "", "物理硬盘健康状态", "", nil},
	{"redfish_ilo_power_watts", iloPower, "PowerControl.#.PowerConsumedWatts", "服务器功耗", "W", []iloTag{{"name", "PowerControl.#.Name"}}},
	{"redfish_ilo_supply_health", iloPower, "PowerSupplies.#.Status.Health", "电源健康状态", "", []iloTag{{"name", "PowerSupplies.#.Name"}, {"bay", "PowerSupplies.#.MemberId"}}},
	{"redfish_ilo_supply_watts", iloPower, "PowerSupplies.#.LastPowerOutputWatts", "电源输出功率", "W", []iloTag{{"name", "PowerSupplies.#.Name"}, {"bay", "PowerSupplies.#.MemberId"}}},
	{"redfish_ilo_fan_speed", iloThermal, "Fans.#.Reading", "风扇转速", "", []iloTag{{"name", "Fans.#.Name"}, {"unit", "Fans.#.ReadingUnits"}}},
	{"redfish_ilo_fan_health", iloThermal, "Fans.#.Status.Health", "风扇健康状态", "", []iloTag{{"name", "Fans.#.Name"}}},
	{"redfish_ilo_temperature_celsius", iloThermal, "Temperatures.#.ReadingCelsius", "传感器温度", "°C", []iloTag{{"name", "Temperatures.#.Name"}}},
	{"redfish_ilo_temperature_health", iloThermal, "Temperatures.#.Status.Health", "温度健康状态", "", []iloTag{{"name", "Temperatures.#.Name"}}},
	{"redfish_ilo_temperature_warning_celsius", iloThermal, "Temperatures.#.UpperThresholdNonCritical", "温度预警值", "°C", []iloTag{{"name", "Temperatures.#.Name"}}},
	{"redfish_ilo_temperature_critical_celsius", iloThermal, "Temperatures.#.UpperThresholdCritical", "温度严重阈值", "°C", []iloTag{{"name", "Temperatures.#.Name"}}},
}

const iloReadme = `# HPE ProLiant iLO 采集

选择可访问 iLO 管理口的 Categraf，填写管理口 IP、HTTPS 端口和只读账号。建议采集间隔 60 秒，超时 10 秒，重试 0 次。请在可信隔离管理网内使用，当前 Redfish 插件不校验服务端证书。

按 ilo.py 和 utils.py 的硬件分组采集。使用 Redfish 的 Systems/1、Chassis/1 及 HPE SmartStorage 资源。连接测试读取系统健康值，单独访问服务首页不能证明账号有读取权限。需要支持这些资源的固件，不适用于只开放旧版 iLO 私有接口的设备。

健康码 1 为正常，2 为警告，3 为严重。服务器健康指标附带型号、序列号、BIOS 和供电状态。风扇转速的单位见 unit 标签。温度以摄氏度计，最高温度按设备内各传感器实时计算。电源、阵列和硬盘按固件实际返回的数据展示；缺少的硬件或接口不会填成正常值。默认仅记录告警事件。`

func iloDefinition() (CatalogDefinition, error) {
	pack := &ProfileDefinition{Name: "iLO采集", Readme: iloReadme}
	var panels []map[string]any
	addPanel := func(title, expr, legend string) {
		index := len(panels)
		id := fmt.Sprintf("ilo-%d", index+1)
		panels = append(panels, map[string]any{
			"id": id, "name": title, "type": "timeseries", "version": "3.1.0", "datasourceCate": "prometheus", "datasourceValue": 0,
			"layout":  map[string]any{"i": id, "x": index % 2 * 12, "y": index / 2 * 8, "w": 12, "h": 8, "isResizable": true},
			"targets": []any{map[string]any{"refId": "A", "expr": expr, "legend": legend, "step": 30}},
			"options": map[string]any{"legend": map[string]any{"placement": "bottom", "displayMode": "list"}},
		})
	}
	for _, m := range iloMetrics {
		note := m.title
		if strings.HasSuffix(m.name, "_health") {
			note += iloHealthNote
		}
		pack.Metrics = append(pack.Metrics, models.BuiltinMetric{Collector: "categraf", Typ: iloIdent, Name: m.name, Expression: m.name, ExpressionType: "promql", Lang: "zh", Note: note, Unit: m.unit, MetricType: "gauge"})
		legend := m.title
		if len(m.tags) > 0 && m.tags[0].Name == "name" {
			legend = "{{name}}"
		}
		if m.name == "redfish_ilo_disk_health" || m.name == "redfish_ilo_array_health" {
			legend = "{{Name}} {{SerialNumber}}"
		}
		if m.unit != "" {
			note += " (" + m.unit + ")"
		}
		addPanel(note, m.name, legend)
	}
	addPanel("最高温度 (°C)", "max(redfish_ilo_temperature_celsius)", "最高温度")
	const board = "HPE ProLiant iLO 硬件总览"
	pack.Dashboards = []models.BuiltinPayload{{Name: board, Type: "dashboard", Content: string(canonical(map[string]any{"name": board, "tags": "HPE iLO", "configs": map[string]any{"version": "3.1.0", "panels": panels}}))}}
	for _, rule := range []struct{ name, expr, action string }{
		{"iLO 采集异常", "redfish_up == 0 or absent_over_time(redfish_ilo_system_health[5m])", "检查管理网络、只读账号权限和 Redfish 系统资源。"},
		{"iLO 硬件健康异常", `{__name__=~"redfish_ilo_.*_health"} >= 2`, "核对 iLO 健康状态和硬件故障记录。"},
	} {
		content := map[string]any{"name": rule.name, "cate": "prometheus", "prod": "metric", "prom_for_duration": 120, "prom_eval_interval": 30,
			"rule_config":    map[string]any{"queries": []any{map[string]any{"prom_ql": rule.expr, "severity": 2, "unit": "none"}}, "version": "v1"},
			"notify_version": 1, "notify_rule_ids": []int{}, "notify_recovered": 1, "notify_repeat_step": 60, "annotations": map[string]string{"action": rule.action},
			"enable_stimes": []string{"00:00"}, "enable_etimes": []string{"23:59"}, "enable_days_of_weeks": [][]string{{"0", "1", "2", "3", "4", "5", "6"}}}
		pack.Alerts = append(pack.Alerts, models.BuiltinPayload{Type: "alert", Cate: "default", Name: rule.name, Content: string(canonical(content))})
	}
	minPort, maxPort := float64(1), float64(65535)
	return CatalogDefinition{Adapter: "redfish", Execution: "collector", Reachability: DefaultReachability, Config: iloRecipe, Pack: pack, Notification: "events_only",
		Compatibility: "HPE ProLiant，需支持 Redfish Systems/1 和 Chassis/1。仅在可信隔离管理网使用 iLO 只读账号。",
		Fields: []DeviceField{
			{Key: "port", Label: "iLO HTTPS 端口", Type: "number", Default: float64(443), Min: &minPort, Max: &maxPort, Required: true},
			{Key: "username", Label: "iLO 用户名", Type: "text", Required: true, Help: "使用具有硬件状态读取权限的只读账号。"},
			{Key: "password", Label: "iLO 密码", Type: "password", Required: true, Secret: true},
		}}, nil
}
