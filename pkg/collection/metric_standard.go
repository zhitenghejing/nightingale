package collection

import (
	"encoding/json"
	"regexp"
	"strconv"
	"strings"

	"github.com/ccfos/nightingale/v6/models"
)

// The prefix belongs to the built-in component, never to a mutable category label.
var metricPrefixes = map[string]string{
	linuxSSHIdent:     "os_linux_x86arm_ssh_",
	linuxX86SNMPIdent: "os_linux_x86arm_snmp_",
	windowsSNMPIdent:  "os_windows_x86_snmp_",
	iloIdent:          "server_hpe_proliant_ilo_",
}

// SNMP entries include calculated values with no single source series. Use the
// original shipped names only for bootstrapping snapshots without codes.
var snmpSuffixes = map[string]string{
	"CPU 使用率": "cpu_usage_percent",
	"有效内存使用率（扣除 buffers/cache）": "memory_effective_usage_percent",
	"物理内存占用率（含 buffers/cache）":  "memory_usage_percent",
	"CPU 核数":                   "cpu_count",
	"1 分钟平均负载":                 "load1",
	"1 分钟负载/核数":                "load1_per_cpu_percent",
	"5 分钟平均负载":                 "load5",
	"5 分钟负载/核数":                "load5_per_cpu_percent",
	"15 分钟平均负载":                "load15",
	"15 分钟负载/核数":               "load15_per_cpu_percent",
	"物理内存总量":                   "memory_total_bytes",
	"物理内存空闲量":                  "memory_free_bytes",
	"物理内存已用量（含 buffers/cache）": "memory_used_bytes",
	"内存 buffers":               "memory_buffers_bytes",
	"内存 cache":                 "memory_cached_bytes",
	"有效内存已用量":                  "memory_effective_used_bytes",
	"内存 buffers 占比":            "memory_buffers_percent",
	"内存 cache 占比":              "memory_cached_percent",
	"Swap 使用率":                 "swap_usage_percent",
	"Swap 总量":                  "swap_total_bytes",
	"Swap 空闲量":                 "swap_free_bytes",
	"Swap 已用量":                 "swap_used_bytes",
	"磁盘累计读取次数":                 "disk_reads_total",
	"磁盘累计写入次数":                 "disk_writes_total",
	"磁盘累计读取字节":                 "disk_read_bytes_total",
	"磁盘累计写入字节":                 "disk_written_bytes_total",
	"磁盘读取 IOPS":                "disk_read_iops",
	"磁盘写入 IOPS":                "disk_write_iops",
	"磁盘读取速率":                   "disk_read_bytes_per_second",
	"磁盘写入速率":                   "disk_written_bytes_per_second",
	"各处理器负载":                   "cpu_core_load_percent",
	"CPU 空闲率":                  "cpu_idle_percent",
	"memAvailReal 空闲内存":        "memory_available_real_bytes",
	"设备运行时间":                   "uptime_seconds",
	"CPU usage":                "cpu_usage_percent",
	"Memory usage":             "memory_usage_percent",
	"Disk usage":               "disk_usage_percent",
	"Network inbound":          "network_receive_bits_per_second",
	"Network outbound":         "network_transmit_bits_per_second",
	"SNMP uptime":              "uptime_seconds",
	"Interface oper status":    "interface_oper_status",
	"Interface admin status":   "interface_admin_status",
	"Interface speed":          "interface_speed_mbps",
	"Interface error rate":     "interface_errors_per_second",
	"Interface discard rate":   "interface_discards_per_second",
}

var metricCodePattern = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

func standardizeMetrics(ident string, metrics []models.BuiltinMetric) {
	prefix := metricPrefixes[ident]
	if prefix == "" {
		return
	}
	for i := range metrics {
		m := &metrics[i]
		if m.StandardCode != "" {
			continue
		}
		var suffix string
		switch ident {
		case linuxSSHIdent:
			if !strings.HasPrefix(m.Expression, "linux_ssh_") {
				continue
			}
			suffix = strings.TrimPrefix(m.Expression, "linux_ssh_")
			if suffix == "cpu_usage_ratio" {
				suffix = "cpu_usage_percent"
				m.Expression = `100 * linux_ssh_cpu_usage_ratio{cpu="all"}`
			}
			if m.Unit == "" {
				switch {
				case strings.HasSuffix(suffix, "_percent"):
					m.Unit = "percent"
				case strings.HasSuffix(suffix, "_bytes"), strings.HasSuffix(suffix, "_bytes_total"):
					m.Unit = "bytes"
				case strings.HasSuffix(suffix, "_seconds"), strings.HasSuffix(suffix, "_seconds_total"):
					m.Unit = "s"
				case strings.HasSuffix(suffix, "_celsius"):
					m.Unit = "°C"
				}
			}
		case iloIdent:
			if !strings.HasPrefix(m.Expression, "redfish_") {
				continue
			}
			suffix = strings.TrimPrefix(strings.TrimPrefix(m.Expression, "redfish_"), "ilo_")
		default:
			suffix = snmpSuffixes[m.Name]
			if suffix == "uptime_seconds" && m.Unit == "seconds" {
				m.Unit = "s"
			}
		}
		if suffix != "" && metricCodePattern.MatchString(prefix+suffix) {
			m.StandardCode = prefix + suffix
		}
	}
}

func validateMetricCodes(ident string, metrics []models.BuiltinMetric) error {
	prefix := metricPrefixes[ident]
	seen := map[string]bool{}
	for _, m := range metrics {
		code := m.StandardCode
		if code == "" {
			continue
		}
		if strings.Count(code, "_") < 4 || !strings.HasPrefix(code, prefix) || len(code) > 191 || !metricCodePattern.MatchString(code) || seen[code] {
			return bad("invalid or duplicate standard metric code")
		}
		seen[code] = true
	}
	return nil
}

// Recompile linked rules against the saved metric, including after a query edit.
// Unlinked native rules (e.g. missing samples or multiple series) stay opaque.
func compileMetricConditions(pack *ProfileDefinition) error {
	metrics := map[string]models.BuiltinMetric{}
	for _, m := range pack.Metrics {
		if m.StandardCode != "" {
			metrics[m.StandardCode] = m
		}
	}
	for i := range pack.Alerts {
		item := &pack.Alerts[i]
		c := item.MetricCondition
		if c == nil {
			continue
		}
		m, ok := metrics[c.Code]
		if !ok || strings.TrimSpace(m.Expression) == "" || c.Threshold == nil {
			return bad("alert requires an existing standard metric and threshold")
		}
		if strings.HasSuffix(c.Code, "_cpu_usage_percent") && (*c.Threshold < 0 || *c.Threshold > 100) {
			return bad("CPU usage threshold must be between 0 and 100")
		}
		switch c.Operator {
		case ">", ">=", "<", "<=", "==", "!=":
		default:
			return bad("invalid metric comparison")
		}
		// Keep exact numeric IDs and native fields we don't edit.
		var rule map[string]any
		dec := json.NewDecoder(strings.NewReader(item.Content))
		dec.UseNumber()
		if !json.Valid([]byte(item.Content)) || dec.Decode(&rule) != nil {
			return bad("invalid native alert rule")
		}
		cfg, _ := rule["rule_config"].(map[string]any)
		queries, _ := cfg["queries"].([]any)
		triggers, _ := cfg["triggers"].([]any)
		if rule["cate"] != "prometheus" || cfg["version"] != "v1" || len(queries) != 1 || len(triggers) != 0 {
			return bad("metric condition requires one v1 query")
		}
		query, ok := queries[0].(map[string]any)
		if !ok {
			return bad("invalid alert query")
		}
		query["prom_ql"] = "(" + m.Expression + ") " + c.Operator + " " + strconv.FormatFloat(*c.Threshold, 'f', -1, 64)
		query["unit"] = m.Unit
		if m.Unit == "" {
			query["unit"] = "none"
		}
		item.Content = string(canonical(rule))
	}
	return nil
}
