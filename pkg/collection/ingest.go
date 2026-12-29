package collection

import (
	"encoding/json"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/prometheus/prompb"
	"gorm.io/gorm"
)

type deviceMetadata struct {
	name               string
	published, current map[string]string
}

// Apply only to an authenticated sample. Remove the exact tags from the
// running task, preserving metric dimensions and the validated ping target.
func (m deviceMetadata) apply(ts prompb.TimeSeries, values map[string]string, ping bool) prompb.TimeSeries {
	for k, v := range m.published {
		if values[k] == v && !(ping && k == "target") {
			delete(values, k)
		}
	}
	for k, v := range m.current {
		if _, exists := values[k]; !exists && !reservedLabel(k) {
			values[k] = v
		}
	}
	values["device_name"] = m.name
	labels := make([]prompb.Label, 0, len(values))
	for k, v := range values {
		labels = append(labels, prompb.Label{Name: k, Value: v})
	}
	sort.Slice(labels, func(i, j int) bool { return labels[i].Name < labels[j].Name })
	ts.Labels = labels
	return ts
}

// FilterSamples authenticates ownership before enrichment or metric-driven registration.
// Rejected old samples still advance the withdrawal observation, without storing values or secrets.
func (s *Store) FilterSamples(writer string, series []prompb.TimeSeries) ([]prompb.TimeSeries, error) {
	out := make([]prompb.TimeSeries, 0, len(series))
	err := s.write(func(tx *gorm.DB) error {
		deviceIDs, collectorIDs, probeIDs, idents, agentIdents := []string{}, []string{}, []string{}, []string{}, []string{}
		for _, ts := range series {
			agentPing, ident := false, ""
			for _, label := range ts.Labels {
				switch label.Name {
				case "collection_device_id":
					deviceIDs = append(deviceIDs, label.Value)
				case "collection_collector_id":
					collectorIDs = append(collectorIDs, label.Value)
				case "probe_id":
					probeIDs = append(probeIDs, label.Value)
				case "ident":
					idents = append(idents, label.Value)
					ident = label.Value
				case "collection_mode":
					agentPing = label.Value == "agent"
				}
			}
			if agentPing {
				agentIdents = append(agentIdents, ident)
			}
		}
		agentOwners, err := AgentPingOwners(tx, sortedUnique(agentIdents))
		if err != nil {
			return err
		}
		var collectors []models.MonitorCollector
		if err := tx.Where("id IN ?", sortedUnique(collectorIDs)).Find(&collectors).Error; err != nil {
			return err
		}
		byID := map[string]models.MonitorCollector{}
		for _, c := range collectors {
			byID[c.ID] = c
		}
		var devices []models.MonitorDevice
		if err := tx.Where("id IN ? OR ident IN ?", sortedUnique(deviceIDs), sortedUnique(idents)).Find(&devices).Error; err != nil {
			return err
		}
		byDevice := map[string]models.MonitorDevice{}
		byIdent := map[string]bool{}
		for _, d := range devices {
			byDevice[d.ID] = d
			byIdent[d.Ident] = true
		}
		var probes []models.MonitorProbe
		if err := tx.Where("id IN ? AND state <> ?", sortedUnique(probeIDs), "cleaned").Find(&probes).Error; err != nil {
			return err
		}
		byProbe := map[string]models.MonitorProbe{}
		for _, p := range probes {
			byProbe[p.ID] = p
		}
		metadata := map[string]deviceMetadata{}
		received := map[string]bool{}
		clockErrors := map[string]bool{}
		rejected := map[string]bool{}
		probeReceived := map[string]string{}
		type hostKeyResult struct{ result, fingerprint string }
		hostKeys := map[string]hostKeyResult{}
		for _, ts := range series {
			labels := map[string]string{}
			reserved := false
			valid := true
			for _, l := range ts.Labels {
				if _, ok := labels[l.Name]; ok {
					valid = false
				}
				if !utf8.ValidString(l.Value) {
					valid = false
				}
				labels[l.Name] = l.Value
				if strings.HasPrefix(l.Name, "collection_") || l.Name == "probe_id" {
					reserved = true
				}
			}
			if !valid {
				continue
			}
			if !reserved {
				if !byIdent[labels["ident"]] {
					out = append(out, ts)
				}
				continue
			}
			if len(ts.Samples) == 0 {
				continue
			}
			collector, ok := byID[labels["collection_collector_id"]]
			if !ok || collector.WriterUser != writer || !collector.Enabled {
				continue
			}
			name := labels["__name__"]
			if name == sshPlugin+"_host_key" && labels["collection_mode"] != "probe" {
				continue
			}
			isPing := pingMetric(name)
			if !isPing && !strings.HasPrefix(name, "snmp_") && !strings.HasPrefix(name, "mysql_") && !strings.HasPrefix(name, "redfish_") && !strings.HasPrefix(name, sshPlugin+"_") {
				continue
			}
			if labels["collection_mode"] == "agent" {
				owner, ok := agentOwners[labels["ident"]]
				if ok && isPing && owner.CollectorID == collector.ID && owner.Revision == labels["collection_revision"] && owner.Address == labels["target"] && labels["collection_device_id"] == "" && labels["probe_id"] == "" {
					out = append(out, deviceMetadata{name: owner.Ident}.apply(ts, labels, true))
				}
				continue
			} else if labels["collection_mode"] == "managed" {
				d, ok := byDevice[labels["collection_device_id"]]
				if !ok {
					continue
				}
				prefix := "snmp_"
				if d.Protocol == "mysql" || d.Protocol == "redfish" {
					prefix = d.Protocol + "_"
				} else if d.Protocol == "ssh" {
					prefix = sshPlugin + "_"
				}
				if !isPing && !strings.HasPrefix(name, prefix) {
					continue
				}
				// Even a previously assigned collector's rejected samples prevent a premature withdrawal observation.
				if d.CollectorID != collector.ID || d.Deleted || !d.Enabled || d.DesiredRevision != labels["collection_revision"] || d.Ident != labels["ident"] || labels["probe_id"] != "" {
					if d.CollectorID == collector.ID {
						rejected[d.ID] = true
					} else {
						var previous int64
						if err := tx.Model(&models.MonitorPublication{}).Where("collector_id = ? AND manifest LIKE ?", collector.ID, "%"+d.ID+":"+labels["collection_revision"]+"%").Count(&previous).Error; err != nil {
							return err
						}
						if previous > 0 {
							rejected[d.ID] = true
						}
					}
					continue
				}
				if labels["snmp_target"] != "" && labels["snmp_target"] != d.Address {
					rejected[d.ID] = true
					continue
				}
				if isPing && labels["target"] != d.Address {
					continue
				}
				meta, ok := metadata[d.ID]
				if !ok {
					meta.name = d.Name
					published, err := taskLabels(d)
					if err != nil {
						return err
					}
					if published != nil {
						meta.published = *published
						if err := json.Unmarshal([]byte(d.Labels), &meta.current); err != nil {
							return err
						}
					}
					metadata[d.ID] = meta
				}
				out = append(out, meta.apply(ts, labels, isPing))
				if isPing {
					continue
				}
				received[d.ID] = true
				for _, sample := range ts.Samples {
					future := s.FutureSeconds
					if future <= 0 {
						future = 30
					}
					if sample.Timestamp > time.Now().Add(time.Duration(future)*time.Second).UnixMilli() {
						clockErrors[d.ID] = true
					}
				}
			} else if labels["collection_mode"] == "probe" {
				if isPing {
					continue
				}
				p, ok := byProbe[labels["probe_id"]]
				if !ok || p.CollectorID != collector.ID || p.Revision != labels["collection_revision"] || labels["collection_device_id"] != "" {
					continue
				}
				if p.Kind == sshHostKeyProbe {
					if name != sshPlugin+"_host_key" || p.Result != "" || p.CleanupAt != 0 || p.Deadline <= time.Now().Unix() {
						continue
					}
					if _, received := hostKeys[p.ID]; received {
						continue
					}
					fingerprint := labels["fingerprint"]
					for _, sample := range ts.Samples {
						if !s.freshProbeSample(sample.Timestamp) {
							continue
						}
						if sample.Value == 1 && validSSHFingerprint(fingerprint) {
							hostKeys[p.ID] = hostKeyResult{"passed", fingerprint}
							break
						}
						if sample.Value == 0 && fingerprint == "" {
							hostKeys[p.ID] = hostKeyResult{result: "failed"}
						}
					}
					continue // Discovery results never enter the metrics datasource.
				}
				if name == sshPlugin+"_host_key" || (p.Kind == "redfish") != strings.HasPrefix(name, "redfish_") {
					continue
				}
				result := ""
				if p.CleanupAt == 0 && p.Deadline > time.Now().Unix() {
					out = append(out, ts)
					// The Redfish service root can be public. Require a sample from the authenticated system endpoint.
					if name == iloHealth || name == "redfish_up" || name == "snmp_up" || name == "mysql_up" || name == sshPlugin+"_up" {
						for _, sample := range ts.Samples {
							if !s.freshProbeSample(sample.Timestamp) {
								continue
							}
							if name != "redfish_up" && sample.Value == 1 || (name == iloHealth && (sample.Value == 2 || sample.Value == 3)) {
								result = "passed"
							} else if sample.Value == 0 && result == "" {
								result = "failed"
							}
						}
					}
				}
				if result != "" || probeReceived[p.ID] == "" {
					probeReceived[p.ID] = result
				}
			}
		}
		now := time.Now().Unix()
		for id := range clockErrors {
			if err := tx.Model(&models.MonitorDevice{}).Where("id = ?", id).Update("last_clock_error_at", now).Error; err != nil {
				return err
			}
		}
		for id := range received {
			if err := tx.Model(&models.MonitorDevice{}).Where("id = ?", id).Update("last_received_at", now).Error; err != nil {
				return err
			}
		}
		for id := range rejected {
			if err := tx.Model(&models.MonitorDevice{}).Where("id = ?", id).Update("last_rejected_at", now).Error; err != nil {
				return err
			}
		}
		for id, key := range hostKeys {
			updates := map[string]interface{}{"last_received_at": now, "result": key.result, "state": "completed", "fingerprint": key.fingerprint}
			if err := tx.Model(&models.MonitorProbe{}).Where("id = ? AND state = ? AND cleanup_at = 0 AND deadline > ?", id, "waiting", now).Updates(updates).Error; err != nil {
				return err
			}
		}
		for id, result := range probeReceived {
			updates := map[string]interface{}{"last_received_at": now}
			if result != "" {
				updates["result"] = result
				updates["state"] = "completed"
			}
			if err := tx.Model(&models.MonitorProbe{}).Where("id = ?", id).Updates(updates).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return out, err
}

func (s *Store) freshProbeSample(timestamp int64) bool {
	future := s.FutureSeconds
	if future <= 0 {
		future = 30
	}
	now := time.Now()
	return timestamp <= now.Add(time.Duration(future)*time.Second).UnixMilli() && timestamp >= now.Add(-90*time.Second).UnixMilli()
}
