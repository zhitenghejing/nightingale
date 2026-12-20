package collection

import (
	"net"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"
)

const iloRecipe = "hpe_ilo_v1"
const iloHealth = "redfish_ilo_system_health"

type iloAddress struct {
	URL      string `toml:"url"`
	Username string `toml:"username"`
	Password string `toml:"password"`
	Timeout  string `toml:"timeout"`
}

type iloTag struct {
	Name string `toml:"name"`
	Path string `toml:"path"`
}

type iloMetric struct {
	Name string   `toml:"name"`
	Path string   `toml:"path"`
	Tags []iloTag `toml:"tags,omitempty"`
}

type iloSet struct {
	URN     string      `toml:"urn"`
	Prefix  string      `toml:"prefix"`
	Metrics []iloMetric `toml:"metrics"`
}

type iloInstance struct {
	Labels    map[string]string `toml:"labels"`
	HostTag   string            `toml:"agent_host_tag"`
	Addresses []iloAddress      `toml:"addresses"`
	Sets      []iloSet          `toml:"sets"`
	Disks     map[string]any    `toml:"disks,omitempty"`
}

type iloConfig struct {
	Interval  int           `toml:"interval"`
	Instances []iloInstance `toml:"instances"`
}

func iloContract(config string) (TemplateConfig, error) {
	if strings.TrimSpace(config) != iloRecipe {
		return TemplateConfig{}, bad("only the fixed HPE iLO Redfish profile is supported")
	}
	cfg := TemplateConfig{RequiredMetrics: []string{"redfish_up", iloHealth}}
	for _, m := range iloMetrics {
		cfg.ProducedMetrics = append(cfg.ProducedMetrics, m.name)
	}
	return cfg, nil
}

func validateILOForm(fields []DeviceField) error {
	required := map[string]string{"username": "text", "password": "password", "port": "number"}
	for _, field := range fields {
		if required[field.Key] != field.Type || !field.Required || len(field.When) > 0 || field.Secret != (field.Key == "password") {
			return bad("invalid iLO field")
		}
		delete(required, field.Key)
	}
	if len(required) != 0 {
		return bad("iLO requires a port, username and encrypted password")
	}
	return nil
}

func compileILO(f DeviceInput, id, revision string, params map[string]any, recipe string, probe bool) (ConfigContent, error) {
	if _, err := iloContract(recipe); err != nil {
		return ConfigContent{}, err
	}
	user, _ := params["username"].(string)
	password, _ := params["password"].(string)
	if strings.TrimSpace(user) == "" || strings.ContainsAny(user, ":\x00\r\n") || password == "" || strings.ContainsAny(password, "\x00\r\n") {
		return ConfigContent{}, bad("invalid iLO credentials")
	}
	labels := collectionLabels(f, id, revision, probe)
	address := iloAddress{"https://" + net.JoinHostPort(f.Address, strconv.Itoa(f.Port)), user, password, strconv.Itoa(f.TimeoutSeconds) + "s"}
	instance := iloInstance{Addresses: []iloAddress{address}, Labels: labels, HostTag: "collection_ilo_target"}
	// Only predefined read-only endpoints are allowed. No host, URLs or secrets in the template.
	indexes := map[string]int{}
	for _, m := range iloMetrics {
		if m.urn == "" || (probe && m.name != iloHealth) {
			continue
		}
		index, ok := indexes[m.urn]
		if !ok {
			index = len(instance.Sets)
			indexes[m.urn] = index
			instance.Sets = append(instance.Sets, iloSet{URN: m.urn, Prefix: "redfish_ilo"})
		}
		set := &instance.Sets[index]
		set.Metrics = append(set.Metrics, iloMetric{strings.TrimPrefix(m.name, "redfish_ilo_"), m.path, m.tags})
	}
	if !probe {
		instance.Disks = map[string]any{
			"urn":       "redfish/v1/Systems/1/SmartStorage/ArrayControllers/",
			"link_path": `Members.#.@odata\.id`, "data_path": "Status.Health", "data_name": "ilo_array_health", "data_tags": []string{"Name", "Id", "SerialNumber"},
			"child": map[string]any{"from_data": true, "urn": `Links.PhysicalDrives.@odata\.id`, "link_path": `Members.#.@odata\.id`, "data_path": "Status.Health", "data_name": "ilo_disk_health", "data_tags": []string{"Name", "Location", "SerialNumber"}},
		}
	}
	raw, err := toml.Marshal(iloConfig{f.IntervalSeconds, []iloInstance{instance}})
	if err != nil {
		return ConfigContent{}, bad("cannot encode iLO configuration")
	}
	return ConfigContent{Format: "toml", Config: string(raw)}, nil
}

func decodeILOHistorical(entries map[string]ConfigContent, collector string) (map[string]historicalDevice, error) {
	out := map[string]historicalDevice{}
	for hash, content := range entries {
		var cfg iloConfig
		if content.Format != "toml" || digest([]byte(content.Config)) != hash || toml.Unmarshal([]byte(content.Config), &cfg) != nil || len(cfg.Instances) != 1 || len(cfg.Instances[0].Addresses) != 1 {
			return nil, bad("invalid historical Redfish configuration")
		}
		ins := cfg.Instances[0]
		l := ins.Labels
		if l["collection_collector_id"] != collector {
			return nil, bad("historical iLO ownership mismatch")
		}
		if l["collection_mode"] == "probe" && l["probe_id"] != "" && l["collection_device_id"] == "" {
			continue
		}
		id := l["collection_device_id"]
		if _, duplicate := out[id]; duplicate || id == "" || l["collection_mode"] != "managed" || l["collection_template_version"] == "" || l["probe_id"] != "" {
			return nil, bad("invalid historical iLO device")
		}
		a := ins.Addresses[0]
		u, err := url.Parse(a.URL)
		if err != nil || u.Scheme != "https" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.Fragment != "" {
			return nil, bad("invalid historical iLO endpoint")
		}
		addr, err := netip.ParseAddrPort(u.Host)
		if err != nil || addr.Addr().Zone() != "" || addr.Port() == 0 {
			return nil, bad("invalid historical iLO address")
		}
		timeout, err := time.ParseDuration(a.Timeout)
		if err != nil || timeout < time.Second || timeout > 10*time.Second || timeout%time.Second != 0 {
			return nil, bad("invalid historical iLO timeout")
		}
		labels := map[string]string{}
		for k, v := range l {
			if !reservedLabel(k) {
				labels[k] = v
			}
		}
		out[id] = historicalDevice{address: addr.Addr().String(), port: int(addr.Port()), interval: cfg.Interval, timeout: int(timeout / time.Second), labels: labels, templateID: l["collection_template_version"], protocol: "redfish", parameters: map[string]any{"username": a.Username}, secrets: map[string]any{"password": a.Password}}
	}
	return out, nil
}
