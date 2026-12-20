package collection

import (
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/prometheus/prometheus/prompb"
	"github.com/stretchr/testify/require"
)

func iloEntry(t *testing.T, s *Store) CatalogEntry {
	t.Helper()
	var component models.BuiltinComponent
	require.NoError(t, s.DB.First(&component, "ident = ?", iloIdent).Error)
	entry, err := s.CatalogEntry(component.ID)
	require.NoError(t, err)
	return entry
}

func TestILOPublication(t *testing.T) {
	s, scope, c, _, token := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}, &models.Board{}, &models.BoardPayload{}, &models.BoardBusigroup{}, &models.AlertRule{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	entry := iloEntry(t, s)
	require.Equal(t, "iLO采集", entry.Name)
	require.Equal(t, "/image/template-logos/hpe.svg", entry.Logo)
	require.NotNil(t, entry.Published)
	require.Equal(t, []string{"机架式服务器", "惠普", "ProLiant"}, entry.Published.CategoryPath)
	require.True(t, entry.Onboarding.Ready)
	require.NoError(t, s.EnsureBuiltinCatalog())
	require.Equal(t, entry.PublishedVersionID, iloEntry(t, s).PublishedVersionID)
	draft := entry.Draft
	draft.Config = "https://other.invalid/"
	require.Error(t, validateDefinition(draft, true))
	draft = entry.Draft
	draft.Fields[2].Type = "text"
	require.Error(t, validateDefinition(draft, true))

	const secret = "synthetic-ilo-secret"
	f := DeviceInput{Name: "ProLiant", Address: "2001:db8::35", GroupID: 1, CollectorID: c.ID, TemplateVersionID: entry.PublishedVersionID, Parameters: map[string]any{"username": "monitor", "password": secret}, Enabled: true}
	d, err := s.SaveDevice(scope, "", "ilo-device", f)
	require.NoError(t, err)
	require.Equal(t, 443, d.Port)
	require.Equal(t, "redfish", d.Protocol)
	require.NotContains(t, string(canonical(d)), secret)
	snapshot, _, err := s.Provider(c.ID, token, "")
	require.NoError(t, err)
	require.Len(t, snapshot.Configs["redfish"], 1)
	for _, config := range snapshot.Configs["redfish"] {
		require.Contains(t, config.Config, "https://[2001:db8::35]:443")
	}
	decoded, err := decodeHistorical(snapshot.Configs, c.ID)
	require.NoError(t, err)
	require.Equal(t, secret, decoded[d.ID].secrets["password"])
	require.Equal(t, d.Address, decoded[d.ID].address)
	accepted, err := s.FilterSamples(c.WriterUser, []prompb.TimeSeries{metric(d, iloHealth, 1, nil), metric(d, "snmp_up", 1, nil), metric(d, "mysql_up", 1, nil)})
	require.NoError(t, err)
	require.Len(t, accepted, 1)

	probe, err := s.CreateProbe(scope, f)
	require.NoError(t, err)
	snapshot, _, err = s.Provider(c.ID, token, "")
	require.NoError(t, err)
	require.Len(t, snapshot.Configs["redfish"], 2)
	decoded, err = decodeHistorical(snapshot.Configs, c.ID)
	require.NoError(t, err)
	require.Len(t, decoded, 1)
	sample := func(name string, value float64) string {
		ts := prompb.TimeSeries{Labels: []prompb.Label{{Name: "__name__", Value: name}, {Name: "collection_collector_id", Value: c.ID}, {Name: "collection_revision", Value: probe.Revision}, {Name: "collection_mode", Value: "probe"}, {Name: "probe_id", Value: probe.ID}}, Samples: []prompb.Sample{{Timestamp: time.Now().UnixMilli(), Value: value}}}
		_, err := s.FilterSamples(c.WriterUser, []prompb.TimeSeries{ts})
		require.NoError(t, err)
		p, err := s.Probe(scope, probe.ID)
		require.NoError(t, err)
		return p.Result
	}
	require.Empty(t, sample("redfish_up", 1))
	require.Empty(t, sample("snmp_up", 1))
	require.Equal(t, "passed", sample(iloHealth, 2))
}

func iloServer(t *testing.T, password string) *net.TCPAddr {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			w.WriteHeader(405)
			return
		}
		if r.URL.Path == "/redfish/v1/" {
			fmt.Fprint(w, "{}")
			return
		}
		user, pass, ok := r.BasicAuth()
		if !ok || user != "monitor" || pass != password {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/" + iloSystem:
			fmt.Fprint(w, `{"Model":"ProLiant","Status":{"Health":"Warning"},"ProcessorSummary":{"Count":2,"Status":{"HealthRollup":"OK"}},"MemorySummary":{"TotalSystemMemoryGiB":128,"Status":{"HealthRollup":"OK"}},"Oem":{"Hpe":{"AggregateHealthStatus":{"Network":{"Status":{"Health":"OK"}},"Storage":{"Status":{"Health":"OK"}}}}}`)
		case "/" + iloThermal:
			fmt.Fprint(w, `{"Fans":[{"Name":"Fan 1","Reading":34,"ReadingUnits":"Percent","Status":{"Health":"OK"}}],"Temperatures":[{"Name":"Inlet","ReadingCelsius":23,"UpperThresholdNonCritical":40,"UpperThresholdCritical":50,"Status":{"Health":"OK"}}]}`)
		case "/" + iloPower:
			fmt.Fprint(w, `{"PowerControl":[{"Name":"Server","PowerConsumedWatts":177}],"PowerSupplies":[{"Name":"PSU 1","MemberId":"1","LastPowerOutputWatts":180,"Status":{"Health":"OK"}}]}`)
		case "/redfish/v1/Systems/1/SmartStorage/ArrayControllers/":
			fmt.Fprint(w, `{"Members":[{"@odata.id":"/array/1"}]}`)
		case "/array/1":
			fmt.Fprint(w, `{"Name":"Controller","Status":{"Health":"OK"},"Links":{"PhysicalDrives":{"@odata.id":"/drives"}}}`)
		case "/drives":
			fmt.Fprint(w, `{"Members":[{"@odata.id":"/drives/1"}]}`)
		case "/drives/1":
			fmt.Fprint(w, `{"Name":"Disk 1","Status":{"Health":"Critical"}}`)
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(srv.Close)
	return srv.Listener.Addr().(*net.TCPAddr)
}
