package main

import (
	"context"
	"crypto/ecdsa"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

const tunnelDevice = "n9evpn0"

type connectorSettings struct {
	routes                                  routes
	origin, target, directory, port, caFile string
}

type enableChange struct {
	enabled bool
	result  chan string
}

type connector struct {
	customCA                        bool
	access                          *sitevpn.Installation
	lanReady                        bool
	routes                          routes
	accessCtx                       context.Context
	stopAccess                      context.CancelFunc
	disabled                        bool
	enable                          chan enableChange
	origin, target, directory, port string
	http                            *http.Client
	wake                            chan struct{}
	remove                          chan chan string
	operation                       sync.Mutex
	management                      sync.Mutex
	mu                              sync.RWMutex
	credential                      credential
	key                             *ecdsa.PrivateKey
	generation                      uint64
	running, connected              bool
	problem                         string
	renewProblem                    string
}

func setting(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

// Page-selected destinations may be private GVA hosts. Check the address
// supplied by the resolver at dial time, including after a DNS change.
func checkGVADestination(_, address string, _ syscall.RawConn) error {
	addr, err := netip.ParseAddrPort(address)
	if err != nil || !addr.Addr().Unmap().IsGlobalUnicast() {
		return errors.New("invalid GVA destination")
	}
	return nil
}

// Explicit local TLS fixtures must use a private CA and a literal loopback
// address or localhost. A DNS name resolving to loopback is never sufficient.
func loopbackAddress(address string) bool {
	host, _, err := net.SplitHostPort(address)
	return err == nil && (host == "localhost" || net.ParseIP(host).IsLoopback())
}

func onlyLoopback(_, address string, _ syscall.RawConn) error {
	if !loopbackAddress(address) {
		return errors.New("expected loopback destination")
	}
	return nil
}

func newConnector(settings connectorSettings) (*connector, error) {
	origin := sitevpn.NormalizeOrigin(settings.origin)
	if settings.origin != "" && origin == "" {
		return nil, errors.New("configure an HTTPS GVA origin")
	}
	host, targetPort, err := net.SplitHostPort(settings.target)
	if settings.target != "" && (err != nil || !safeHost(host) || !portOK(targetPort)) {
		return nil, errors.New("configure a fixed Nightingale host:port for the optional relay")
	}
	if err := settings.routes.validate(origin); err != nil {
		return nil, err
	}
	if !portOK(settings.port) || !filepath.IsAbs(settings.directory) {
		return nil, errors.New("configure a tunnel port and absolute state directory")
	}
	if err := os.MkdirAll(settings.directory, 0700); err != nil {
		return nil, err
	}
	if err := os.Chmod(settings.directory, 0700); err != nil {
		return nil, err
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	if origin == "" {
		transport.Proxy = nil
	}
	transport.DialContext = func(ctx context.Context, network, address string) (net.Conn, error) {
		d := net.Dialer{Timeout: 10 * time.Second, Control: checkGVADestination}
		if settings.caFile != "" && loopbackAddress(address) {
			d.Control = onlyLoopback
		}
		return d.DialContext(ctx, network, address)
	}
	transport.TLSClientConfig = &tls.Config{MinVersion: tls.VersionTLS12}
	if settings.caFile != "" {
		raw, err := os.ReadFile(settings.caFile)
		if err != nil {
			return nil, err
		}
		roots := x509.NewCertPool()
		if !roots.AppendCertsFromPEM(raw) {
			return nil, errors.New("invalid GVA root CA")
		}
		transport.TLSClientConfig.RootCAs = roots
	}
	c := &connector{
		customCA:  settings.caFile != "",
		routes:    settings.routes,
		origin:    origin,
		target:    settings.target,
		directory: settings.directory,
		port:      settings.port,

		wake:   make(chan struct{}, 1),
		remove: make(chan chan string),
		enable: make(chan enableChange),
	}
	c.http = &http.Client{
		Transport: transport, Timeout: 10 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	if raw, err := os.ReadFile(filepath.Join(c.directory, "enabled.json")); err == nil {
		var enabled bool
		if json.Unmarshal(raw, &enabled) != nil {
			return nil, errors.New("invalid VPN enable setting")
		}
		c.disabled = !enabled
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	raw, err := os.ReadFile(filepath.Join(c.directory, credentialName))
	if errors.Is(err, os.ErrNotExist) {
		return c, nil
	}
	if err != nil || json.Unmarshal(raw, &c.credential) != nil {
		return nil, errors.New("invalid stored VPN credentials")
	}
	// Migrate legacy credentials only with their original deployment setting.
	if c.credential.GVAOrigin == "" {
		c.credential.GVAOrigin = origin
	}
	if saved := c.credential.GVAOrigin; saved == "" || sitevpn.NormalizeOrigin(saved) != saved || (origin != "" && saved != origin) {
		return nil, errors.New("restore the GVA origin for this VPN pairing")
	}
	c.key, err = readOrCreateKey(c.directory)
	if err != nil || !c.routes.accepts(c.credential.SiteAccess) || c.credential.validate(c.key, time.Now(), false) != nil {
		return nil, errors.New("stored VPN credentials do not match a valid site key")
	}
	c.generation = 1
	c.rotateAccessLocked()
	return c, nil
}

func portOK(value string) bool {
	port, err := strconv.ParseUint(value, 10, 16)
	return err == nil && port > 0 && strconv.FormatUint(port, 10) == value
}

func (c *connector) snapshot() (credential, *ecdsa.PrivateKey, uint64) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.credential, c.key, c.generation
}

func (c *connector) appliedStatus() sitevpn.Status {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.statusLocked()
}

func (c *connector) statusLocked() sitevpn.Status {
	result := sitevpn.Status{Configured: true, Enabled: !c.disabled, State: "unpaired", Problem: c.problem}
	result.GVAOrigin, result.OriginEditable = c.origin, c.origin == ""
	if c.credential.GVAOrigin != "" {
		result.GVAOrigin = c.credential.GVAOrigin
	}
	if c.disabled {
		result.State = "disabled"
		result.Problem = ""
	}
	if c.credential.SiteID == "" {
		return result
	}
	if a := c.credential.SiteAccess; a != nil {
		result.Access = &sitevpn.AccessStatus{SiteID: a.SiteID, LocalOrigin: a.LocalOrigin, RemoteOrigin: a.RemoteOrigin, Issuer: a.Issuer, ExpiresAt: a.ExpiresAt.Format(time.RFC3339), Proxy: "disabled", State: "pending"}
		now := time.Now()
		_, fingerprint, expiry := a.PublicCA()
		result.Access.IngressCAFingerprint = fingerprint
		result.Access.IngressCAExpiresAt = expiry.UTC().Format(time.RFC3339)
		switch {
		case !now.Before(expiry):
			result.Access.IngressCAState = "expired"
		case !now.Add(90 * 24 * time.Hour).Before(expiry):
			result.Access.IngressCAState = "renew"
		}
		if c.routes.lanBind != "" && !c.disabled && now.Before(a.ExpiresAt) {
			result.Access.Proxy = "unavailable"
			if c.lanReady {
				result.Access.Proxy = "ready"
			}
		}
		if c.disabled {
			result.Access.State = "disabled"
		} else if !now.Before(a.ExpiresAt) {
			result.Access.State = "expired"
			if result.Access.IngressCAState == "expired" {
				result.Problem = "certificate_expired"
			}
		}
	}
	result.SiteID = c.credential.SiteID
	result.CustomerName = c.credential.CustomerName
	result.SiteName = strings.TrimSpace(c.credential.SiteName)
	result.Server = net.JoinHostPort(c.credential.RemoteHost, strconv.Itoa(c.credential.RemotePort))
	result.Protocol = c.credential.Protocol
	result.ExpiresAt = c.credential.ExpiresAt.Format(time.RFC3339)
	switch {
	case c.disabled:
		result.State, result.Problem = "disabled", ""
		return result
	case !time.Now().Before(c.credential.ExpiresAt):
		result.State, result.Problem = "expired", "certificate_expired"
	case c.connected:
		result.State = "connected"
		result.TunnelAddress = c.credential.TunnelAddress
	case c.running:
		result.State = "connecting"
	default:
		result.State = "disconnected"
	}
	if result.Problem == "" {
		result.Problem = c.renewProblem
	}
	return result
}

func (c *connector) publish(value credential, key *ecdsa.PrivateKey) error {
	raw, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err := writePrivate(c.directory, credentialName, raw); err != nil {
		return err
	}
	c.mu.Lock()
	if (c.credential.SiteAccess == nil) != (value.SiteAccess == nil) || c.credential.SiteID != value.SiteID || c.credential.CertificatePEM != value.CertificatePEM || c.credential.RemoteHost != value.RemoteHost ||
		c.credential.RemotePort != value.RemotePort || c.credential.TunnelAddress != value.TunnelAddress ||
		c.credential.ServerName != value.ServerName || c.credential.Protocol != value.Protocol ||
		c.credential.CAPEM != value.CAPEM || c.credential.TLSCryptKey != value.TLSCryptKey {
		c.generation++
		c.connected, c.running, c.problem = false, false, ""
	}
	c.credential, c.key, c.renewProblem = value, key, ""
	c.rotateAccessLocked()
	c.mu.Unlock()
	select {
	case c.wake <- struct{}{}:
	default:
	}
	return nil
}

func (c *connector) pair(ctx context.Context, input sitevpn.PairRequest) string {
	code := input.Code
	embedded, ok := sitevpn.EnrollmentOrigin(code)
	if !ok {
		return "invalid_code"
	}
	if !c.operation.TryLock() {
		return "operation_pending"
	}
	defer c.operation.Unlock()
	status := c.appliedStatus()
	if !status.Enabled && embedded == "" {
		return "connector_disabled"
	}
	origin := status.GVAOrigin
	if input.GVAOrigin != "" {
		origin = sitevpn.NormalizeOrigin(input.GVAOrigin)
	}
	if embedded != "" {
		if (input.GVAOrigin != "" && origin != embedded) || (status.GVAOrigin != "" && status.GVAOrigin != embedded) {
			return "origin_locked"
		}
		origin = embedded
	}
	if origin == "" {
		return "invalid_origin"
	}
	if c.origin != "" && origin != c.origin {
		return "origin_locked"
	}
	key, err := readOrCreateKey(c.directory)
	if err != nil {
		return "storage_error"
	}
	value, problem := c.requestCredential(ctx, origin, "enroll", code, key)
	if problem != "" {
		return problem
	}
	if !c.routes.accepts(value.SiteAccess) || value.validate(key, time.Now(), true) != nil {
		return "enrollment_rejected"
	}
	if embedded != "" && value.SiteAccess == nil {
		return "enrollment_rejected"
	}
	if err := c.publish(value, key); err != nil {
		return "storage_error"
	}
	if !status.Enabled {
		// The disabled supervisor has no running session. Wake it only after successful publication.
		if err := writePrivate(c.directory, "enabled.json", []byte("true")); err != nil {
			return "storage_error"
		}
		c.mu.Lock()
		c.disabled = false
		c.rotateAccessLocked()
		c.mu.Unlock()
		select {
		case c.wake <- struct{}{}:
		default:
		}
	}
	return ""
}

func (c *connector) renew(ctx context.Context) {
	c.renewIfDue(ctx, time.Now())
}

func (c *connector) renewIfDue(ctx context.Context, now time.Time) {
	if !c.operation.TryLock() {
		return
	}
	defer c.operation.Unlock()
	if !c.appliedStatus().Enabled {
		return
	}
	prior, key, _ := c.snapshot()
	if key == nil || now.Before(prior.renewAt()) || prior.expiredRoot(now) {
		return
	}
	value, problem := c.requestCredential(ctx, prior.GVAOrigin, "renew", prior.RenewalToken, key)
	if value.SiteName == "" {
		value.SiteName = prior.SiteName
	}
	if value.CustomerName == "" {
		value.CustomerName = prior.CustomerName
	}
	if value.RenewalToken == "" {
		value.RenewalToken = prior.RenewalToken
	}
	if problem == "" && (!c.routes.accepts(value.SiteAccess) || !value.matches(prior) || value.validate(key, time.Now(), true) != nil) {
		problem = "renewal_rejected"
	}
	if problem == "" && c.publish(value, key) != nil {
		problem = "storage_error"
	}
	c.mu.Lock()
	if problem != "" {
		c.renewProblem = "renewal_failed"
	}
	c.mu.Unlock()
}

func (c *connector) removeConnection(ctx context.Context) string {
	if !c.operation.TryLock() {
		return "operation_pending"
	}
	defer c.operation.Unlock()

	result := make(chan string, 1)
	select {
	case c.remove <- result:
		return <-result
	case <-ctx.Done():
		return "operation_pending"
	}
}

func (c *connector) testConnection() sitevpn.Status {
	value, key, generation := c.snapshot()
	ready := key != nil && time.Now().Before(value.ExpiresAt) && c.tunnelConnected(value.TunnelAddress)

	c.mu.RLock()
	defer c.mu.RUnlock()
	status := c.statusLocked()
	if generation != c.generation || status.State == "disabled" || status.State == "unpaired" || status.State == "expired" {
		if status.State == "connected" {
			status.State = "connecting"
			status.TunnelAddress = ""
		}
		return status
	}
	if ready {
		status.State = "connected"
		status.TunnelAddress = value.TunnelAddress
		status.Problem = ""
	} else if status.State == "connected" {
		status.State, status.Problem = "disconnected", "tunnel_unavailable"
		status.TunnelAddress = ""
	}
	return status
}

func (c *connector) setEnabled(ctx context.Context, enabled bool) string {
	if !c.operation.TryLock() {
		return "operation_pending"
	}
	defer c.operation.Unlock()
	result := make(chan string, 1)
	select {
	case c.enable <- enableChange{enabled: enabled, result: result}:
		return <-result
	case <-ctx.Done():
		return "operation_pending"
	}
}

func (c *connector) control() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /site-access", c.siteAccess)
	mux.HandleFunc("GET /site-access/{route}", c.backchannel)
	send := func(w http.ResponseWriter, status int, problem string) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(status)
		_ = json.NewEncoder(w).Encode(sitevpn.Reply{Status: c.appliedStatus(), Error: problem})
	}
	mux.HandleFunc("PUT /enabled", func(w http.ResponseWriter, r *http.Request) {
		var input sitevpn.EnableRequest
		if json.NewDecoder(http.MaxBytesReader(w, r.Body, 128)).Decode(&input) != nil || input.Enabled == nil {
			send(w, http.StatusBadRequest, "invalid_request")
			return
		}
		problem := c.setEnabled(r.Context(), *input.Enabled)
		if problem != "" {
			send(w, http.StatusConflict, problem)
			return
		}
		send(w, http.StatusOK, "")
	})
	mux.HandleFunc("GET /status", func(w http.ResponseWriter, _ *http.Request) {
		send(w, http.StatusOK, "")
	})
	mux.HandleFunc("POST /test", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		_ = json.NewEncoder(w).Encode(sitevpn.Reply{Status: c.testConnection()})
	})
	mux.HandleFunc("DELETE /connection", func(w http.ResponseWriter, r *http.Request) {
		switch problem := c.removeConnection(r.Context()); problem {
		case "":
			send(w, http.StatusOK, "")
		case "operation_pending":
			send(w, http.StatusConflict, problem)
		default:
			send(w, http.StatusInternalServerError, problem)
		}
	})
	mux.HandleFunc("POST /pair", func(w http.ResponseWriter, r *http.Request) {
		var input sitevpn.PairRequest
		raw, err := io.ReadAll(http.MaxBytesReader(w, r.Body, sitevpn.MaxPairBody))
		if err != nil || json.Unmarshal(raw, &input) != nil {
			send(w, http.StatusBadRequest, "invalid_code")
			return
		}
		switch problem := c.pair(r.Context(), input); problem {
		case "":
			send(w, http.StatusOK, "")
		case "operation_pending":
			send(w, http.StatusConflict, problem)
		default:
			send(w, http.StatusBadRequest, problem)
		}
	})
	return mux
}

func controlListener(socket string) (net.Listener, error) {
	directoryMode, socketMode := os.FileMode(0700), os.FileMode(0600)
	if os.Getenv("N9E_SITE_VPN_SOCKET_GROUP_ACCESS") == "true" {
		directoryMode, socketMode = 0750, 0660
	}
	if !filepath.IsAbs(socket) {
		return nil, errors.New("absolute control socket path required")
	}
	if err := os.MkdirAll(filepath.Dir(socket), directoryMode); err != nil {
		return nil, err
	}
	if info, err := os.Lstat(socket); err == nil {
		if info.Mode()&os.ModeSocket == 0 {
			return nil, errors.New("control socket path occupied")
		}
		conn, err := net.DialTimeout("unix", socket, time.Second)
		if err == nil {
			conn.Close()
			return nil, errors.New("connector is already active")
		}
		if err = os.Remove(socket); err != nil {
			return nil, err
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	listener, err := net.Listen("unix", socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(socket, socketMode); err != nil {
		listener.Close()
		return nil, err
	}
	return listener, nil
}

func run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	c, err := newConnector(connectorSettings{
		routes: routes{
			control:       os.Getenv("N9E_SITE_VPN_CONTROL_TARGET"),
			issuer:        os.Getenv("N9E_SITE_VPN_SSO_TARGET"),
			trustedIssuer: os.Getenv("N9E_SITE_VPN_SSO_ISSUER"),
			lanBind:       os.Getenv("N9E_SITE_VPN_LAN_TLS_BIND"),
			lanIP:         os.Getenv("N9E_SITE_VPN_LAN_IP"),
			lanApp:        os.Getenv("N9E_SITE_VPN_LAN_APP"),
		},
		origin:    os.Getenv("N9E_SITE_VPN_GVA_ORIGIN"),
		target:    os.Getenv("N9E_SITE_VPN_NIGHTINGALE"),
		directory: setting("N9E_SITE_VPN_STATE_DIR", "/var/lib/n9e-site-vpn"),
		port:      setting("N9E_SITE_VPN_PORT", "8443"),
		caFile:    os.Getenv("N9E_SITE_VPN_CA_FILE"),
	})
	if err != nil {
		return err
	}
	listener, err := controlListener(setting(sitevpn.SocketEnv, "/run/n9e-site-vpn/control.sock"))
	if err != nil {
		return err
	}
	defer listener.Close()
	server := &http.Server{Handler: c.control(), ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 15 * time.Second, WriteTimeout: 15 * time.Second}
	defer server.Close()
	supervised := make(chan struct{})
	go func() {
		defer close(supervised)
		c.supervise(ctx)
	}()
	failure := make(chan error, 1)
	go func() { failure <- server.Serve(listener) }()
	select {
	case <-ctx.Done():
		<-supervised
		return nil
	case err := <-failure:
		cancel()
		<-supervised
		return err
	}
}

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx); err != nil {
		log.Fatal(err)
	}
}
