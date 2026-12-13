package collection

import (
	"encoding/base64"
	"net"
	"net/netip"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

const sshPlugin = "linux_ssh"
const sshHostKeyProbe = "ssh_host_key"
const sshRecipe = "linux_readonly_v1"

var sshProducedMetrics = []string{
	sshPlugin + "_memory_free_bytes",
	sshPlugin + "_memory_buffers_bytes",
	sshPlugin + "_memory_cached_bytes",
	sshPlugin + "_listening_socket",

	sshPlugin + "_up",
	sshPlugin + "_os_info",
	sshPlugin + "_system_services",
	sshPlugin + "_disk_io_seconds_total",
	sshPlugin + "_disk_reads_seconds_total",
	sshPlugin + "_disk_writes_seconds_total",
	sshPlugin + "_tcp_listeners_by_port",
	sshPlugin + "_process_group_cpu_percent",
	sshPlugin + "_process_group_rss_bytes",
	sshPlugin + "_system_info",
	sshPlugin + "_cpu_info",
	sshPlugin + "_cpu_usage_ratio",
	sshPlugin + "_uptime_seconds",
	sshPlugin + "_cpu_count",
	sshPlugin + "_load1",
	sshPlugin + "_load5",
	sshPlugin + "_load15",
	sshPlugin + "_memory_total_bytes",
	sshPlugin + "_memory_available_bytes",
	sshPlugin + "_swap_total_bytes",
	sshPlugin + "_swap_free_bytes",
	sshPlugin + "_filesystem_size_bytes",
	sshPlugin + "_filesystem_used_bytes",
	sshPlugin + "_filesystem_available_bytes",
	sshPlugin + "_disk_reads_total",
	sshPlugin + "_disk_writes_total",
	sshPlugin + "_disk_read_bytes_total",
	sshPlugin + "_disk_written_bytes_total",
	sshPlugin + "_network_receive_bytes_total",
	sshPlugin + "_network_transmit_bytes_total",
	sshPlugin + "_network_receive_packets_total",
	sshPlugin + "_network_transmit_packets_total",
	sshPlugin + "_network_interface_info",
	sshPlugin + "_tcp_connections",
	sshPlugin + "_tcp_listeners",
	sshPlugin + "_process_count",
	sshPlugin + "_process_cpu_percent",
	sshPlugin + "_process_rss_bytes",
	sshPlugin + "_docker_containers",
	sshPlugin + "_docker_images",
	sshPlugin + "_docker_engine_info",
	sshPlugin + "_docker_container_cpu_percent",
	sshPlugin + "_docker_container_memory_percent",
	sshPlugin + "_gpu_utilization_percent",
	sshPlugin + "_gpu_temperature_celsius",
	sshPlugin + "_gpu_memory_used_bytes",
	sshPlugin + "_gpu_memory_total_bytes",
	sshPlugin + "_gpu_info",
	sshPlugin + "_gpu_ecc_corrected_total",
	sshPlugin + "_gpu_ecc_uncorrected_total",
	sshPlugin + "_xfs_project_used_bytes",
	sshPlugin + "_xfs_project_limit_bytes",
}

var sshRequiredMetrics = []string{"linux_ssh_up", "linux_ssh_uptime_seconds", "linux_ssh_cpu_usage_ratio", "linux_ssh_memory_total_bytes"}

type sshInstance struct {
	Address         string            `toml:"address"`
	Username        string            `toml:"username"`
	Password        string            `toml:"password"`
	HostKey         string            `toml:"host_key"`
	TimeoutSeconds  int               `toml:"timeout_seconds"`
	DiscoverHostKey bool              `toml:"discover_host_key,omitempty"`
	Probe           bool              `toml:"probe"`
	Labels          map[string]string `toml:"labels"`
}

type sshConfig struct {
	Interval  int           `toml:"interval"`
	Instances []sshInstance `toml:"instances"`
}

func sshContract(config string) (TemplateConfig, error) {
	if strings.TrimSpace(config) != sshRecipe {
		return TemplateConfig{}, bad("SSH collection requires the fixed Linux read-only recipe")
	}
	return TemplateConfig{RequiredMetrics: append([]string(nil), sshRequiredMetrics...), ProducedMetrics: append([]string(nil), sshProducedMetrics...)}, nil
}

func validateSSHForm(fields []DeviceField) error {
	required := map[string]string{"port": "number", "username": "text", "password": "password", "host_key": "text"}
	for _, f := range fields {
		want, ok := required[f.Key]
		if !ok || f.Type != want || !f.Required || len(f.When) != 0 {
			return bad("invalid Linux SSH device field")
		}
		delete(required, f.Key)
	}
	if len(required) != 0 {
		return bad("Linux SSH requires port, username, password and host fingerprint fields")
	}
	return nil
}

func validSSHFingerprint(fingerprint string) bool {
	fp, err := base64.RawStdEncoding.DecodeString(strings.TrimPrefix(fingerprint, "SHA256:"))
	return strings.HasPrefix(fingerprint, "SHA256:") && err == nil && len(fp) == 32
}

func (s sshInstance) validCredentials() bool {
	return s.Username != "" && s.Password != "" && validSSHFingerprint(s.HostKey)
}

func compileSSH(f DeviceInput, id, revision string, params map[string]interface{}, recipe string, probe bool) (ConfigContent, error) {
	if _, err := sshContract(recipe); err != nil {
		return ConfigContent{}, err
	}
	labels := make(map[string]string, len(f.Labels)+6)
	for k, v := range f.Labels {
		labels[k] = v
	}
	labels["ident"] = f.Ident
	labels["collection_collector_id"] = f.CollectorID
	labels["collection_revision"] = revision
	labels["collection_template_version"] = f.TemplateVersionID
	if probe {
		labels["collection_mode"] = "probe"
		labels["probe_id"] = id
	} else {
		labels["collection_mode"] = "managed"
		labels["collection_device_id"] = id
	}
	ins := sshInstance{Address: net.JoinHostPort(f.Address, strconv.Itoa(f.Port)), TimeoutSeconds: f.TimeoutSeconds, Probe: probe, Labels: labels}
	ins.Username, _ = params["username"].(string)
	ins.Password, _ = params["password"].(string)
	ins.HostKey, _ = params["host_key"].(string)
	if !ins.validCredentials() {
		return ConfigContent{}, bad("Linux SSH requires a username, encrypted password and SHA256 host fingerprint")
	}
	b, err := toml.Marshal(sshConfig{f.IntervalSeconds, []sshInstance{ins}})
	if err != nil {
		return ConfigContent{}, bad("Linux SSH configuration encoding failed")
	}
	return ConfigContent{Format: "toml", Config: string(b)}, nil
}

func decodeSSHHistorical(entries map[string]ConfigContent, collector string) (map[string]historicalDevice, error) {
	out := map[string]historicalDevice{}
	for hash, content := range entries {
		var config sshConfig
		if content.Format != "toml" || digest([]byte(content.Config)) != hash || toml.Unmarshal([]byte(content.Config), &config) != nil || len(config.Instances) != 1 {
			return nil, bad("invalid historical SSH configuration")
		}
		ins := config.Instances[0]
		id := ins.Labels["collection_device_id"]
		template := ins.Labels["collection_template_version"]
		if ins.Labels["collection_collector_id"] != collector {
			return nil, bad("historical SSH collector mismatch")
		}
		if ins.Probe && ins.Labels["collection_mode"] == "probe" && ins.Labels["probe_id"] != "" && id == "" {
			continue
		}
		if ins.Probe || ins.DiscoverHostKey || ins.Labels["collection_mode"] != "managed" || id == "" || template == "" || ins.Labels["probe_id"] != "" {
			return nil, bad("historical SSH device identity is missing")
		}
		if _, exists := out[id]; exists {
			return nil, bad("duplicate historical SSH device")
		}
		host, port, err := net.SplitHostPort(ins.Address)
		address, ipErr := netip.ParseAddr(host)
		number, portErr := strconv.Atoi(port)
		if err != nil || ipErr != nil || address.Zone() != "" || portErr != nil || number < 1 || number > 65535 || !ins.validCredentials() {
			return nil, bad("invalid historical SSH endpoint or credentials")
		}
		labels := map[string]string{}
		for k, v := range ins.Labels {
			if !reservedLabel(k) {
				labels[k] = v
			}
		}
		out[id] = historicalDevice{
			address: host, port: number, interval: config.Interval, timeout: ins.TimeoutSeconds, templateID: template,
			protocol: "ssh", labels: labels, parameters: map[string]interface{}{"username": ins.Username, "host_key": ins.HostKey},
			secrets: map[string]interface{}{"password": ins.Password},
		}
	}
	return out, nil
}

func validSSHTimeout(seconds int) bool {
	return seconds >= 2 && seconds <= 60
}
