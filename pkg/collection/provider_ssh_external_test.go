package collection

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/golang/snappy"
	"github.com/prometheus/prometheus/prompb"
	"github.com/stretchr/testify/require"
	"golang.org/x/crypto/ssh"
)

func TestCategrafLinuxSSH(t *testing.T) {
	binary := os.Getenv("N9E_TEST_CATEGRAF_BINARY")
	if binary == "" {
		t.Skip("set N9E_TEST_CATEGRAF_BINARY to the pinned build with the Linux SSH plugin")
	}
	const password = "synthetic-ssh-password"
	address, fingerprint, _ := collectionSSHFixture(t, password)
	s, scope, c, _, token := testStore(t)
	require.NoError(t, s.DB.AutoMigrate(&models.BuiltinComponent{}, &models.Board{}, &models.BoardPayload{}, &models.BoardBusigroup{}, &models.AlertRule{}))
	require.NoError(t, s.EnsureBuiltinCatalog())
	var component models.BuiltinComponent
	require.NoError(t, s.DB.First(&component, "ident = ?", linuxSSHIdent).Error)
	entry, err := s.CatalogEntry(component.ID)
	require.NoError(t, err)
	f := DeviceInput{
		Name: "Linux SSH fixture", Address: address.IP.String(), Port: address.Port, IntervalSeconds: 15,
		GroupID: 1, CollectorID: c.ID, TemplateVersionID: entry.PublishedVersionID, Enabled: true,
		Parameters: map[string]interface{}{"username": "monitor", "password": password, "host_key": fingerprint},
	}
	d, err := s.SaveDevice(scope, "", "categraf-ssh-fixture", f)
	require.NoError(t, err)

	// The same provider snapshot and writer must serve SNMP, SSH and iLO.
	snmpAddress := newSNMPFixture(t).LocalAddr().(*net.UDPAddr)
	community, err := s.SaveCredential(scope, "", CredentialInput{Name: "SNMP fixture", GroupID: 1, Community: "fixture-community"})
	require.NoError(t, err)
	snmpInput := deviceInput(c, community, snmpAddress.IP.String())
	snmpInput.Ident, snmpInput.Port, snmpInput.IntervalSeconds = "snmp-fixture", snmpAddress.Port, 15
	snmpDevice, err := s.SaveDevice(scope, "", "categraf-snmp-fixture", snmpInput)
	require.NoError(t, err)
	iloAddr := iloServer(t, password)
	ilo, err := s.SaveDevice(scope, "", "ilo-fixture", DeviceInput{Name: "iLO fixture", Ident: "ilo-test", Address: iloAddr.IP.String(), Port: iloAddr.Port, GroupID: 1, CollectorID: c.ID, IntervalSeconds: 15, TemplateVersionID: iloEntry(t, s).PublishedVersionID, Parameters: map[string]any{"username": "monitor", "password": password}, Enabled: true})
	require.NoError(t, err)
	snapshot, _, err := s.Provider(c.ID, token, "")
	require.NoError(t, err)
	require.Len(t, snapshot.Configs["redfish"], 1)
	require.Len(t, snapshot.Configs["snmp"], 1)
	require.Len(t, snapshot.Configs[sshPlugin], 1)

	var mu sync.Mutex
	metrics := map[string]float64{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == "GET" {
			user, secret, _ := r.BasicAuth()
			snapshot, _, err := s.Provider(user, secret, r.URL.Query().Get("version"))
			if err != nil {
				w.WriteHeader(403)
				return
			}
			_ = json.NewEncoder(w).Encode(snapshot)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			w.WriteHeader(400)
			return
		}
		body, err = snappy.Decode(nil, body)
		var request prompb.WriteRequest
		if err != nil || request.Unmarshal(body) != nil {
			w.WriteHeader(400)
			return
		}
		filtered, err := s.FilterSamples(c.WriterUser, request.Timeseries)
		if err != nil {
			w.WriteHeader(500)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		for _, item := range filtered {
			labels := map[string]string{}
			for _, label := range item.Labels {
				labels[label.Name] = label.Value
			}
			if labels["collection_device_id"] == ilo.ID && labels["collection_revision"] == ilo.DesiredRevision {
				metrics[labels["__name__"]] = item.Samples[len(item.Samples)-1].Value
			}
			if labels["collection_device_id"] == snmpDevice.ID && labels["collection_revision"] == snmpDevice.DesiredRevision && labels["__name__"] == "snmp_uptime" {
				metrics["snmp_uptime"] = item.Samples[len(item.Samples)-1].Value
			}
			if labels["collection_device_id"] == d.ID && labels["device_name"] == d.Name && labels["collection_revision"] == d.DesiredRevision {
				metrics[labels["__name__"]] = item.Samples[len(item.Samples)-1].Value
			}
		}
		w.WriteHeader(204)
	}))
	defer server.Close()
	dir := t.TempDir()
	config := fmt.Sprintf(`[global]
hostname = "ssh-collection-fixture"
interval = 1
providers = ["http"]
print_configs = false
[log]
file_name = "stdout"
[http_provider]
remote_url = %q
basic_auth_user = %q
basic_auth_pass = %q
timeout = 1
reload_interval = 1
[writer_opt]
batch = 1
chan_size = 10000
[[writers]]
url = %q
timeout = 1000
[http]
enable = false
[heartbeat]
enable = false
[ibex]
enable = false
`, server.URL+"/configs", c.ID, token, server.URL+"/write")
	require.NoError(t, os.WriteFile(filepath.Join(dir, "config.toml"), []byte(config), 0600))
	logPath := filepath.Join(dir, "collector.log")
	log, err := os.Create(logPath)
	require.NoError(t, err)
	defer log.Close()
	process := exec.Command(binary, "-configs", dir)
	process.Stdout, process.Stderr = log, log
	require.NoError(t, process.Start())
	defer func() {
		_ = process.Process.Kill()
		_ = process.Wait()
		data, _ := os.ReadFile(logPath)
		require.NotContains(t, string(data), password)
	}()

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		for _, m := range iloMetrics {
			if _, ok := metrics[m.name]; !ok {
				return false
			}
		}
		return metrics["snmp_uptime"] > 0 && metrics["linux_ssh_up"] == 1 && metrics["linux_ssh_uptime_seconds"] == 42 &&
			metrics["linux_ssh_cpu_usage_ratio"] == 0.25 && metrics["linux_ssh_memory_total_bytes"] == 4096
	}, 30*time.Second, 100*time.Millisecond, "one collector must deliver SNMP, SSH and iLO samples to managed Remote Write")

	func() {
		mu.Lock()
		defer mu.Unlock()
		require.Equal(t, float64(2), metrics[iloHealth])
		require.Equal(t, float64(3), metrics["redfish_ilo_disk_health"])
		require.Equal(t, float64(23), metrics["redfish_ilo_temperature_celsius"])
	}()
	discoveryScope := Scope{ActorID: scope.ActorID + 1, Admin: true}
	discoveryAddress, discoveryFingerprint, discoveryAuth := collectionSSHFixture(t, password)
	discovery, err := s.CreateSSHHostKeyProbe(discoveryScope, SSHHostKeyProbeInput{
		Address: discoveryAddress.IP.String(), Port: discoveryAddress.Port, GroupID: f.GroupID,
		CollectorID: c.ID, TemplateVersionID: f.TemplateVersionID,
	})
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		current, err := s.Probe(discoveryScope, discovery.ID)
		return err == nil && current.Result == "passed" && current.Fingerprint == discoveryFingerprint
	}, 25*time.Second, 100*time.Millisecond, "collector must report the observed public host key")
	require.Zero(t, discoveryAuth.Load(), "host key discovery must not authenticate")
	require.NoError(t, s.CleanupProbes())
	savedKey, err := s.Probe(discoveryScope, discovery.ID)
	require.NoError(t, err)
	require.Equal(t, discoveryFingerprint, savedKey.Fingerprint)
	require.Positive(t, savedKey.CleanupAt)

	f.ProbeDeviceID, f.RecordVersion = d.ID, d.RecordVersion
	probe, err := s.CreateProbe(scope, f)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		current, err := s.Probe(scope, probe.ID)
		return err == nil && current.Result == "passed"
	}, 25*time.Second, 100*time.Millisecond, "collector must run the SSH connection probe")
	require.NoError(t, s.CancelProbe(scope, probe.ID))

	wrongAddress, _, authAttempts := collectionSSHFixture(t, password)
	f.Address, f.Port, f.ProbeDeviceID, f.RecordVersion = wrongAddress.IP.String(), wrongAddress.Port, "", 0
	f.Parameters["host_key"] = "SHA256:AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"
	probe, err = s.CreateProbe(scope, f)
	require.NoError(t, err)
	require.Eventually(t, func() bool {
		current, err := s.Probe(scope, probe.ID)
		return err == nil && current.Result == "failed"
	}, 25*time.Second, 100*time.Millisecond, "wrong host fingerprints must fail SSH connection probes")
	require.Zero(t, authAttempts.Load(), "password authentication must not start for an untrusted host key")
}

func collectionSSHFixture(t *testing.T, password string) (*net.TCPAddr, string, *atomic.Int64) {
	t.Helper()
	_, key, err := ed25519.GenerateKey(rand.Reader)
	require.NoError(t, err)
	signer, err := ssh.NewSignerFromKey(key)
	require.NoError(t, err)
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = listener.Close() })
	var attempts atomic.Int64
	config := &ssh.ServerConfig{PasswordCallback: func(meta ssh.ConnMetadata, pass []byte) (*ssh.Permissions, error) {
		attempts.Add(1)
		if meta.User() != "monitor" || string(pass) != password {
			return nil, fmt.Errorf("unexpected fixture authentication")
		}
		return nil, nil
	}}
	config.AddHostKey(signer)
	go func() {
		for {
			raw, err := listener.Accept()
			if err != nil {
				return
			}
			go func() {
				defer raw.Close()
				_ = raw.SetDeadline(time.Now().Add(5 * time.Second))
				conn, channels, requests, err := ssh.NewServerConn(raw, config)
				if err != nil {
					return
				}
				defer conn.Close()
				go ssh.DiscardRequests(requests)
				for channel := range channels {
					if channel.ChannelType() != "session" {
						_ = channel.Reject(ssh.UnknownChannelType, "requires a session")
						continue
					}
					stream, requests, err := channel.Accept()
					if err != nil {
						return
					}
					for req := range requests {
						var command struct{ Command string }
						ok := req.Type == "exec" && ssh.Unmarshal(req.Payload, &command) == nil &&
							(command.Command == "true" || command.Command == "sh -s")
						_ = req.Reply(ok, nil)
						if !ok {
							continue
						}
						if command.Command == "sh -s" {
							_, _ = io.Copy(io.Discard, stream)
							_, _ = io.WriteString(stream, "uptime_seconds\t42\ncpu_usage_ratio\t0.25\tall\nmemory_total_bytes\t4096\n")
						}
						_, _ = stream.SendRequest("exit-status", false, ssh.Marshal(struct{ Code uint32 }{}))
						_ = stream.Close()
						break
					}
				}
			}()
		}
	}()
	return listener.Addr().(*net.TCPAddr), ssh.FingerprintSHA256(signer.PublicKey()), &attempts
}
