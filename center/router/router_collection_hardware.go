package router

import (
	"context"
	"errors"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/collection"
	"github.com/gin-gonic/gin"
	"github.com/prometheus/common/model"
	"gorm.io/gorm"
)

// Serial numbers are labels on the iLO system metric, not identifiers on
// monitor_device. Bind every sample to an authorized current device revision.
type hardwareSource struct {
	ID, Name, CollectorID, DesiredRevision, OS string
	DatasourceID                               int64
	IntervalSeconds                            int
}

func (d hardwareSource) owns(s *model.Sample, now time.Time) bool {
	return s != nil && string(s.Metric["collection_device_id"]) == d.ID &&
		string(s.Metric["collection_collector_id"]) == d.CollectorID &&
		string(s.Metric["collection_revision"]) == d.DesiredRevision &&
		s.Metric["collection_mode"] == "managed" &&
		s.Timestamp.Time().Unix() >= now.Unix()-int64(max(120, d.IntervalSeconds*3)) &&
		!math.IsNaN(float64(s.Value)) && !math.IsInf(float64(s.Value), 0)
}

func (rt *Router) collectionHardwareBySerial(c *gin.Context) {
	serial := strings.TrimSpace(c.Query("serial"))
	if serial == "" || len(serial) > 240 {
		collectionReply(c, nil, &collection.Error{Code: 400, Message: "invalid serial number"})
		return
	}
	scope, err := rt.collectionScope(c)
	if err != nil {
		collectionReply(c, nil, err)
		return
	}
	ctx, cancel := context.WithTimeout(c.Request.Context(), 6*time.Second)
	defer cancel()
	query := rt.Collection.DB.WithContext(ctx).Table("monitor_device AS d").
		Joins("JOIN monitor_collector AS mc ON mc.id = d.collector_id").
		Where("d.enabled = ? AND d.deleted = ? AND mc.enabled = ? AND d.protocol = ?", true, false, true, "redfish")
	if !scope.Admin {
		query = query.Where("d.group_id IN ?", scope.ReadGroups)
	}
	var sources []int64
	if err = query.Session(&gorm.Session{}).Distinct("mc.datasource_id").Pluck("mc.datasource_id", &sources).Error; err != nil {
		collectionReply(c, nil, err)
		return
	}
	allowed := rt.collectionDatasourcePermissions(c)
	now := time.Now()
	// Exact, case-insensitive match. Escape both the regex and PromQL string.
	expr := fmt.Sprintf(`redfish_ilo_system_health{collection_mode="managed",serial=~%q}`, `(?i)\s*`+regexp.QuoteMeta(serial)+`\s*`)
	var match hardwareSource
	var system *model.Sample
	for _, source := range sources {
		if allowed != nil && !allowed[source] {
			continue
		}
		samples, err := rt.hardwareSamples(ctx, source, expr, now)
		if err != nil {
			collectionReply(c, nil, err)
			return
		}
		byID := make(map[string][]*model.Sample)
		var ids []string
		for _, sample := range samples {
			if sample == nil || !strings.EqualFold(strings.TrimSpace(string(sample.Metric["serial"])), serial) {
				continue
			}
			id := string(sample.Metric["collection_device_id"])
			if byID[id] == nil {
				ids = append(ids, id)
			}
			byID[id] = append(byID[id], sample)
		}
		if len(ids) == 0 {
			continue
		}
		var devices []hardwareSource
		err = query.Session(&gorm.Session{}).Select("d.id, d.name, d.collector_id, d.desired_revision, d.interval_seconds, mc.datasource_id, t.os").
			Joins("LEFT JOIN target AS t ON t.ident = d.ident").
			Where("mc.datasource_id = ? AND d.id IN ?", source, ids).Scan(&devices).Error
		if err != nil {
			collectionReply(c, nil, err)
			return
		}
		for _, device := range devices {
			for _, sample := range byID[device.ID] {
				if !device.owns(sample, now) {
					continue
				}
				if system != nil && match.ID != device.ID {
					collectionReply(c, gin.H{"status": "ambiguous"}, nil)
					return
				}
				if system == nil || sample.Timestamp > system.Timestamp {
					match, system = device, sample
				}
			}
		}
	}
	if system == nil {
		collectionReply(c, gin.H{"status": "missing"}, nil)
		return
	}
	expr = fmt.Sprintf(`{__name__=~"redfish_ilo_(cpu_count|memory_gib|supply_health|supply_watts)",collection_mode="managed",collection_device_id=%q,collection_collector_id=%q,collection_revision=%q}`, match.ID, match.CollectorID, match.DesiredRevision)
	samples, err := rt.hardwareSamples(ctx, match.DatasourceID, expr, now)
	if err != nil {
		collectionReply(c, nil, err)
		return
	}
	collectionReply(c, gin.H{"status": "matched", "name": match.Name, "model": system.Metric["model"], "hardware": match.hardwareFields(samples, now)}, nil)
}

func (rt *Router) hardwareSamples(ctx context.Context, source int64, expr string, now time.Time) (model.Vector, error) {
	if rt.PromClients == nil {
		return nil, errors.New("datasource unavailable")
	}
	client := rt.PromClients.GetCli(source)
	if client == nil {
		return nil, errors.New("datasource unavailable")
	}
	value, warnings, err := client.Query(ctx, expr, now)
	if err != nil {
		return nil, err
	}
	vector, ok := value.(model.Vector)
	if !ok || len(warnings) > 0 {
		return nil, errors.New("incomplete hardware lookup")
	}
	return vector, nil
}

func (d hardwareSource) hardwareFields(samples model.Vector, now time.Time) gin.H {
	fields := gin.H{}
	if d.OS != "" {
		fields["os"] = d.OS
	}
	bays := map[string]bool{}
	var cpu, memory *model.Sample
	for _, s := range samples {
		if !d.owns(s, now) {
			continue
		}
		switch s.Metric[model.MetricNameLabel] {
		case "redfish_ilo_cpu_count":
			if cpu == nil || s.Timestamp > cpu.Timestamp {
				cpu = s
			}
		case "redfish_ilo_memory_gib":
			if memory == nil || s.Timestamp > memory.Timestamp {
				memory = s
			}
		case "redfish_ilo_supply_health", "redfish_ilo_supply_watts":
			// Older firmware emits "[]" for every bay. Series counts on
			// those machines cannot distinguish one supply from several.
			bay := strings.TrimSpace(string(s.Metric["bay"]))
			if bay != "" && bay != "[]" && bay != "null" && bay != "N/A" {
				bays[bay] = true
			}
		}
	}
	if cpu != nil {
		if cpu.Value > 0 && cpu.Value == model.SampleValue(int(cpu.Value)) {
			fields["cpuCount"] = int(cpu.Value)
		}
		if name := strings.TrimSpace(string(cpu.Metric["model"])); name != "" && name != "[]" {
			fields["cpuModel"] = name
		}
	}
	if memory != nil && memory.Value > 0 {
		fields["memory"] = strconv.FormatFloat(float64(memory.Value), 'f', -1, 64) + " GiB"
	}
	if len(bays) > 0 {
		fields["powerCount"] = len(bays)
	}
	return fields
}
