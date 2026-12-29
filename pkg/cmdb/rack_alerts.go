package cmdb

import (
	"net"
	"net/netip"
	"net/url"
	"strings"
	"unicode"

	"gorm.io/gorm"
)

type RackAlert struct {
	ID          int64  `json:"id,string"`
	RuleName    string `json:"rule_name"`
	Severity    int    `json:"severity"`
	TriggerTime int64  `json:"trigger_time"`
}

// ReadRackAlerts matches visible current events to CMDB equipment by IP.
// The caller supplies the event query after applying the user's permissions.
func ReadRackAlerts(query *gorm.DB, devices []Document) (map[string][]RackAlert, error) {
	result := make(map[string][]RackAlert)
	deviceIPs := rackDeviceIPs(devices)
	if len(deviceIPs) == 0 {
		return result, nil
	}
	// Current events are streamed with only the columns used to associate or display them.
	rows, err := query.Select(`alert_cur_event.id, COALESCE(alert_cur_event.rule_name, ''), alert_cur_event.severity,
		COALESCE(alert_cur_event.trigger_time, 0), COALESCE(alert_cur_event.target_ident, ''),
		COALESCE(target.host_ip, ''), COALESCE(alert_cur_event.tags, ''), COALESCE(alert_cur_event.original_tags, '')`).
		Joins("LEFT JOIN target ON target.ident = alert_cur_event.target_ident AND target.ident <> ''").
		Where("alert_cur_event.severity IN ?", []int{1, 2, 3, 4}).
		Order("alert_cur_event.severity, alert_cur_event.trigger_time DESC, alert_cur_event.id DESC").Rows()
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var event RackAlert
		var ident, hostIP, tags, originalTags string
		if err := rows.Scan(&event.ID, &event.RuleName, &event.Severity, &event.TriggerTime, &ident, &hostIP, &tags, &originalTags); err != nil {
			return nil, err
		}
		address := rackAlertIP(ident, hostIP, tags, originalTags)
		for _, id := range deviceIPs[address] {
			result[id] = append(result[id], event)
		}
	}
	return result, rows.Err()
}

func rackDeviceIPs(devices []Document) map[netip.Addr][]string {
	result := make(map[netip.Addr][]string)
	for _, device := range devices {
		id, _ := device["id"].(string)
		if id == "" {
			continue
		}
		seen := make(map[netip.Addr]bool)
		for _, key := range []string{"businessIp", "managementIp"} {
			text, _ := device[key].(string)
			for _, value := range strings.FieldsFunc(text, func(r rune) bool { return unicode.IsSpace(r) || strings.ContainsRune(",，、;；", r) }) {
				if addr := parseRackIP(value); addr.IsValid() && !seen[addr] {
					seen[addr] = true
					result[addr] = append(result[addr], id)
				}
			}
		}
	}
	return result
}

func rackAlertIP(ident, hostIP, tags, originalTags string) netip.Addr {
	addresses := make(map[string]netip.Addr)
	// Prefer current address labels, falling back to the original series labels.
	for _, raw := range []string{originalTags, tags} {
		for tag := range strings.SplitSeq(raw, ",,") {
			if key, value, ok := strings.Cut(tag, "="); ok {
				if addr := parseRackIP(value); addr.IsValid() {
					addresses[key] = addr
				}
			}
		}
	}
	// An explicit monitored endpoint takes precedence over the collector's identity or address.
	for _, key := range []string{"snmp_target", "device_ip", "target"} {
		if addr := addresses[key]; addr.IsValid() {
			return addr
		}
	}
	for _, value := range []string{ident, hostIP} {
		if addr := parseRackIP(value); addr.IsValid() {
			return addr
		}
	}
	for _, key := range []string{"ident", "host_ip", "ip", "agent_host", "instance", "host"} {
		if addr := addresses[key]; addr.IsValid() {
			return addr
		}
	}
	return netip.Addr{}
}

func parseRackIP(value string) netip.Addr {
	value = strings.TrimSpace(value)
	if strings.Contains(value, "://") {
		endpoint, err := url.Parse(value)
		if err != nil {
			return netip.Addr{}
		}
		value = endpoint.Hostname()
	} else if host, _, err := net.SplitHostPort(value); err == nil {
		value = host
	}
	addr, err := netip.ParseAddr(value)
	if err != nil {
		return netip.Addr{}
	}
	return addr.WithZone("").Unmap()
}
