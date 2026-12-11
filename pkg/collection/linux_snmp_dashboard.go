package collection

import (
	"encoding/binary"
	"fmt"
	"net/netip"
	"strconv"
	"strings"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/common/model"
)

const linuxSNMPDashboardReadme = `

## Linux 系统仪表盘扩展

网络流量使用 IF-MIB，优先使用每个接口的 64 位计数器。延迟和丢包来自托管 ICMP。
进程由 HOST-RESOURCES-MIB 提供 CPU累计时长和内存。端口采用 TCP-MIB 与 UDP-MIB，
支持按 OID 索引解析地址和端口，并用设备报告的 PID 关联进程名。
不支持现代端口表的设备可使用旧版 IPv4 表。视图未开放或设备未报告 PID 时，保留能读取的项目。
`

func (s *Store) LinuxSNMPPanelQueries(device models.MonitorDevice, panel string) (map[string]string, error) {
	if device.Protocol != "snmp_v2c" {
		return nil, bad("Linux SNMP panels require an SNMP device")
	}
	template, err := loadTemplate(s.DB, device.TemplateVersionID)
	if err != nil {
		return nil, err
	}
	linux := false
	if template.Catalog != nil {
		for _, part := range template.Catalog.CategoryPath {
			linux = linux || strings.EqualFold(part, "Linux")
		}
	}
	if !linux {
		return nil, bad("Linux SNMP panels require a Linux template")
	}
	queries, err := linuxSNMPPanelQueries(device, panel)
	if err != nil || panel != "process" || template.Profile == nil {
		return queries, err
	}
	for _, metric := range template.Profile.Metrics {
		if metric.Name == "物理内存总量" && metric.Expression != "" {
			total, err := scopeExpression(metric.Expression, device)
			if err == nil {
				queries[metric.Name] = total
			}
			break
		}
	}
	return queries, nil
}

func linuxSNMPPanelQueries(device models.MonitorDevice, panel string) (map[string]string, error) {
	var queries map[string]string
	switch panel {
	case "network":
		queries = map[string]string{
			"网络接收速率": "8 * (rate(snmp_linux_network_in_octets64[5m]) or on(index) rate(snmp_linux_network_in_octets32[5m]))",
			"网络发送速率": "8 * (rate(snmp_linux_network_out_octets64[5m]) or on(index) rate(snmp_linux_network_out_octets32[5m]))",
			"网络延迟":   "ping_average_response_ms",
			"丢包率":    "ping_percent_packet_loss",
		}
	case "process":
		queries = map[string]string{
			"进程 CPU 使用率": "clamp_min(irate(snmp_linux_process_cpu_centiseconds[5m]), 0)",
			"进程内存使用量":    "1024 * snmp_linux_process_memory_kib",
		}
	case "ports":
		queries = map[string]string{
			"tcp":        "snmp_linux_tcp_listener_pid",
			"udp":        "snmp_linux_udp_endpoint_pid",
			"tcp_legacy": "snmp_linux_tcp_legacy_state == 2",
			"udp_legacy": "snmp_linux_udp_legacy_port",
			"process":    "snmp_linux_process_memory_kib",
		}
		for name, query := range queries {
			base, _, _ := strings.Cut(query, " ")
			queries[name] = fmt.Sprintf("(%s) and (time() - timestamp(%s) < %d)", query, base, max(60, device.IntervalSeconds*2))
		}
	default:
		return nil, bad("invalid Linux SNMP dashboard panel")
	}
	for name, expr := range queries {
		scoped, err := scopeExpression(expr, device)
		if err != nil {
			return nil, err
		}
		queries[name] = scoped
	}
	return queries, nil
}

// LinuxSNMPListenerSeries decodes the index columns of the MIB tables and
// prefers records with a PID when both current and legacy tables report a socket.
func LinuxSNMPListenerSeries(results map[string]model.Value, now model.Time) model.Matrix {
	names := map[string]model.LabelValue{}
	for _, row := range matrixResult(results["process"]) {
		if hasCurrentSNMPSample(row, now) {
			names[string(row.Metric["index"])] = row.Metric["process"]
		}
	}
	rows := model.Matrix{}
	seen := map[string]bool{}
	for _, table := range []string{"tcp", "udp", "tcp_legacy", "udp_legacy"} {
		for _, row := range matrixResult(results[table]) {
			if !hasCurrentSNMPSample(row, now) {
				continue
			}
			protocol, _, legacy := strings.Cut(table, "_")
			address, port, ok := snmpListenerIndex(string(row.Metric["index"]), protocol, legacy)
			if !ok {
				continue
			}
			pid := ""
			sample := row.Values[len(row.Values)-1]
			if !legacy && sample.Value > 0 && sample.Value <= 1<<32-1 && sample.Value == model.SampleValue(uint32(sample.Value)) {
				pid = strconv.FormatUint(uint64(sample.Value), 10)
			}
			endpoint := protocol + "/" + address + "/" + port
			if (legacy && seen[endpoint]) || seen[endpoint+"/"+pid] {
				continue
			}
			seen[endpoint], seen[endpoint+"/"+pid] = true, true
			process := names[pid]
			if process == "" && pid != "" {
				process = model.LabelValue("PID " + pid)
			}
			metric := model.Metric{"protocol": model.LabelValue(protocol), "address": model.LabelValue(address), "port": model.LabelValue(port), "process": process}
			rows = append(rows, &model.SampleStream{Metric: metric, Values: []model.SamplePair{{Timestamp: sample.Timestamp, Value: 1}}})
		}
	}
	return rows
}

func matrixResult(value model.Value) model.Matrix {
	result, _ := value.(model.Matrix)
	return result
}

func hasCurrentSNMPSample(row *model.SampleStream, at model.Time) bool {
	return len(row.Values) > 0 && row.Values[len(row.Values)-1].Timestamp == at
}

func snmpListenerIndex(index, protocol string, legacy bool) (string, string, bool) {
	parts := strings.Split(strings.TrimPrefix(index, "."), ".")
	if len(parts) > 48 {
		return "", "", false
	}
	ids := make([]uint32, len(parts))
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil {
			return "", "", false
		}
		ids[i] = uint32(n)
	}
	var addr string
	var tail []uint32
	var ok bool
	if legacy {
		if (protocol == "tcp" && len(ids) != 10) || (protocol == "udp" && len(ids) != 5) {
			return "", "", false
		}
		addr, ok = inetIndexAddress(1, ids[:4])
		tail = ids[4:]
	} else {
		addr, tail, ok = decodeInetIndex(ids)
	}
	if !ok || len(tail) == 0 || tail[0] == 0 || tail[0] > 65535 {
		return "", "", false
	}
	port := strconv.FormatUint(uint64(tail[0]), 10)
	if !legacy {
		tail = tail[1:]
		if protocol == "udp" {
			remote, rest, ok := decodeInetIndex(tail)
			if !ok || len(rest) != 2 || rest[0] != 0 || (remote != "*" && remote != "0.0.0.0" && remote != "::") {
				return "", "", false
			}
		} else if len(tail) != 0 {
			return "", "", false
		}
	}
	return addr, port, true
}

func decodeInetIndex(ids []uint32) (string, []uint32, bool) {
	if len(ids) < 2 || ids[1] > uint32(len(ids)-2) {
		return "", nil, false
	}
	end := 2 + int(ids[1])
	addr, ok := inetIndexAddress(ids[0], ids[2:end])
	return addr, ids[end:], ok
}

func inetIndexAddress(kind uint32, ids []uint32) (string, bool) {
	length := map[uint32]int{0: 0, 1: 4, 2: 16, 3: 8, 4: 20}
	if n, ok := length[kind]; !ok || len(ids) != n {
		return "", false
	}
	if kind == 0 {
		return "*", true
	}
	var octets [20]byte
	for i, id := range ids {
		if id > 255 {
			return "", false
		}
		octets[i] = byte(id)
	}
	addressLength := len(ids)
	if kind == 3 || kind == 4 {
		addressLength -= 4
	}
	address, ok := netip.AddrFromSlice(octets[:addressLength])
	if !ok {
		return "", false
	}
	if kind == 3 || kind == 4 {
		zone := binary.BigEndian.Uint32(octets[addressLength : addressLength+4])
		if address.Is6() {
			return address.WithZone(strconv.FormatUint(uint64(zone), 10)).String(), true
		}
		return fmt.Sprintf("%s%%%d", address, zone), true
	}
	return address.String(), true
}
