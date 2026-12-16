package cmdb

import (
	"context"
	"encoding/json"
	"errors"
)

type Catalog struct {
	Rooms []Room `json:"rooms"`
	Racks []Rack `json:"racks"`
}

func (s *Store) Catalog(ctx context.Context) (Catalog, error) {
	out := Catalog{Rooms: []Room{}, Racks: []Rack{}}
	db := s.DB.WithContext(ctx)
	if err := db.Order("name").Find(&out.Rooms).Error; err != nil {
		return out, err
	}
	return out, db.Order("name").Find(&out.Racks).Error
}

type MobileAssetPage struct {
	List []Document `json:"list"`
	Next string     `json:"next"`
}

// MobileAssets returns the fields used by the existing device, rack and warranty views.
func (s *Store) MobileAssets(ctx context.Context, after string) (MobileAssetPage, error) {
	const size = 200
	const pageBytes = 768 << 10 // Leave room below the GVA-to-site response limit.
	var rows []assetRow
	query := assetRows(s.DB.WithContext(ctx), false).Order("cmdb_device.id").Limit(size + 1)
	if after != "" {
		query = query.Where("cmdb_device.id > ?", after)
	}
	out := MobileAssetPage{List: []Document{}}
	if err := query.Scan(&rows).Error; err != nil {
		return out, err
	}
	encodedBytes := 0
	for i, row := range rows {
		if i == size {
			out.Next = rows[i-1].ID
			break
		}
		doc := row.document()
		device := Document{"id": row.ID, "rackId": row.RackID}
		for _, key := range []string{"customer", "room", "rack", "uStart", "uEnd", "type", "vendor", "model", "serial", "hostname",
			"businessIp", "managementIp", "business", "note", "level", "lifecycle", "cpuModel", "cpuCount",
			"memory", "memoryNote", "powerCount", "os", "warrantyStart", "warrantyEnd", "expire", "warrantyType",
			"monitored", "alertEnabled", "monitorState", "assetMaterialId"} {
			switch value := doc[key].(type) {
			case string, float64, int, bool:
				device[key] = value
			}
		}
		if disks, ok := doc["disks"].([]interface{}); ok {
			clean := make([]Document, 0, len(disks))
			for _, value := range disks {
				if disk, ok := value.(map[string]interface{}); ok {
					model, _ := disk["model"].(string)
					description, _ := disk["description"].(string)
					count, _ := disk["count"].(float64)
					clean = append(clean, Document{"model": model, "description": description, "count": count})
				}
			}
			device["disks"] = clean
		}
		encoded, err := json.Marshal(device)
		if err != nil {
			return out, err
		}
		if i > 0 && encodedBytes+len(encoded) > pageBytes {
			out.Next = rows[i-1].ID
			break
		}
		if len(encoded) > 1000<<10 {
			return out, errors.New("CMDB device exceeds the mobile response limit")
		}
		encodedBytes += len(encoded) + 1
		out.List = append(out.List, device)
	}
	return out, nil
}
