package router

import (
	"context"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/memsto"
	"github.com/ccfos/nightingale/v6/models"
	prompkg "github.com/ccfos/nightingale/v6/pkg/prom"
	"github.com/ccfos/nightingale/v6/prom"
	"github.com/prometheus/common/model"
	"github.com/prometheus/prometheus/promql/parser"
	"github.com/stretchr/testify/require"
)

type hardwareProm struct {
	prompkg.API
	queries         []string
	systems, fields model.Vector
}

func (p *hardwareProm) Query(_ context.Context, expr string, _ time.Time) (model.Value, prompkg.Warnings, error) {
	p.queries = append(p.queries, expr)
	if strings.HasPrefix(expr, "redfish_ilo_system_health") {
		return p.systems, nil, nil
	}
	return p.fields, nil, nil
}

func TestCollectionHardwareBySerial(t *testing.T) {
	r, rt, collector, _ := collectionRouterFixture(t)
	const serial = "SN.1+A"
	path := "/api/n9e/collection/hardware-by-serial?serial=" + url.QueryEscape("  sn.1+a ")
	db := rt.Collection.DB
	device := models.MonitorDevice{ID: "one", Name: "rack 1", Ident: "ilo1", Protocol: "redfish", GroupID: 1, Enabled: true, CollectorID: collector.ID, DesiredRevision: "new", RequestKey: "one"}
	require.NoError(t, db.Create(&device).Error)
	require.NoError(t, db.Create(&models.Target{Ident: device.Ident, OS: "Linux"}).Error)
	sample := func(id, metric string, value model.SampleValue, labels ...string) *model.Sample {
		m := model.Metric{"__name__": model.LabelValue("redfish_ilo_" + metric), "collection_collector_id": model.LabelValue(collector.ID), "collection_device_id": model.LabelValue(id), "collection_revision": "new", "collection_mode": "managed"}
		for i := 0; i < len(labels); i += 2 {
			m[model.LabelName(labels[i])] = model.LabelValue(labels[i+1])
		}
		return &model.Sample{Metric: m, Timestamp: model.Now(), Value: value}
	}
	client := &hardwareProm{
		systems: model.Vector{
			sample("one", "system_health", 2, "serial", serial, "model", "Gen9"),
			sample("one", "system_health", 1, "serial", serial, "collection_revision", "old"),
			sample("two", "system_health", 1, "serial", serial),
		},
		fields: model.Vector{
			sample("two", "cpu_count", 80, "model", "other"),
			sample("one", "cpu_count", 2, "model", "Xeon"),
			sample("one", "memory_gib", 1000, "collection_revision", "old"),
			sample("one", "memory_gib", 128),
			sample("one", "supply_health", 1, "bay", "1"),
			sample("one", "supply_watts", 86, "bay", "1"),
			sample("one", "supply_health", 1, "bay", "2"),
			sample("one", "supply_health", 1, "bay", "[]"),
		},
	}
	rt.PromClients = &prom.PromClientMap{ReaderClients: map[int64]prompkg.API{1: client}}
	call := func(user string) string {
		w := collectionCall(r, "GET", path, nil, user)
		require.Equal(t, 200, w.Code, w.Body.String())
		return w.Body.String()
	}
	require.Equal(t, 401, collectionCall(r, "GET", path, nil, "").Code)
	require.Contains(t, call("collection-outsider"), "missing")
	require.Empty(t, client.queries)
	require.JSONEq(t, `{"dat":{"status":"matched","name":"rack 1","model":"Gen9","hardware":{"cpuModel":"Xeon","cpuCount":2,"memory":"128 GiB","powerCount":2,"os":"Linux"}},"err":""}`, call("collection-reader"))
	require.Len(t, client.queries, 2)
	for _, expr := range client.queries {
		_, err := parser.ParseExpr(expr)
		require.NoError(t, err)
	}
	require.Contains(t, client.queries[0], `sn\\.1\\+a`)
	require.Contains(t, client.queries[1], `collection_revision="new"`)
	require.Contains(t, client.queries[1], `collection_device_id="one"`)
	other := device
	other.ID, other.RequestKey, other.Ident, other.GroupID = "two", "two", "ilo2", 2
	require.NoError(t, db.Create(&other).Error)
	require.Contains(t, call("collection-admin"), "ambiguous")
	require.Contains(t, call("collection-reader"), "matched")
	require.NoError(t, db.Model(&other).Update("enabled", false).Error)
	require.Contains(t, call("collection-admin"), "matched")
	client.systems[0].Timestamp = model.TimeFromUnix(time.Now().Unix() - 3600)
	require.Contains(t, call("collection-reader"), "missing")
	client.systems[0].Timestamp = model.Now()
	client.queries = nil
	rt.DatasourceCache = &memsto.DatasourceCacheType{DatasourceFilter: func([]*models.Datasource, *models.User) []*models.Datasource { return nil }}
	require.Contains(t, call("collection-reader"), "missing")
	require.Empty(t, client.queries)
}
