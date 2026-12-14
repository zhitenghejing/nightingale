package sitevpn

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"io"
	"net/http"
	"time"
)

// Access is the signed-in-place material returned only to the connector's
// enrollment and renewal requests. Never return this type from the web API.
type Access struct {
	MobileKey       string    `json:"mobileKey,omitempty"`
	NotifyKey       string    `json:"notifyKey,omitempty"`
	Version         int       `json:"version"`
	SiteID          string    `json:"siteId"`
	TenantID        string    `json:"tenantId"`
	SiteName        string    `json:"siteName"`
	LocalOrigin     string    `json:"localOrigin"`
	RemoteOrigin    string    `json:"remoteOrigin"`
	ControlOrigin   string    `json:"controlOrigin"`
	ControlCAPEM    string    `json:"controlCaPem"`
	AgentCertPEM    string    `json:"agentCertPem"`
	IngressCAPEM    string    `json:"ingressCaPem"`
	IngressCertPEM  string    `json:"ingressCertPem"`
	Issuer          string    `json:"issuer"`
	ClientID        string    `json:"clientId"`
	ClientSecret    string    `json:"clientSecret"`
	LANClientID     string    `json:"lanClientId"`
	LANClientSecret string    `json:"lanClientSecret"`
	GatewayKey      string    `json:"gatewayKey"`
	ExpiresAt       time.Time `json:"expiresAt"`
}

// Installation is shared with the center through its private Unix socket only.
// It deliberately excludes the VPN key, profile and renewal token.
type Installation struct {
	GVAOrigin     string `json:"gvaOrigin"`
	Access        Access `json:"access"`
	AgentKeyPEM   string `json:"agentKeyPem"`
	IngressKeyPEM string `json:"ingressKeyPem"`
	Revision      string `json:"revision"`
}

// AccessStatus is the complete allowlist for the local administrator's page.
type AccessStatus struct {
	IngressCAState       string `json:"ingressCaState,omitempty"`
	IngressCAExpiresAt   string `json:"ingressCaExpiresAt,omitempty"`
	IngressCAFingerprint string `json:"ingressCaFingerprint,omitempty"`
	SiteID               string `json:"siteId"`
	LocalOrigin          string `json:"localOrigin"`
	RemoteOrigin         string `json:"remoteOrigin"`
	Issuer               string `json:"issuer"`
	ExpiresAt            string `json:"expiresAt"`
	Proxy                string `json:"proxy"`
	State                string `json:"state"`
}

// ReadInstallation returns nil for unpaired, VPN-only, disabled and expired sites.
func ReadInstallation(ctx context.Context, socket string) (*Installation, error) {
	value, _, err := PollInstallation(ctx, socket, "")
	return value, err
}

// PollInstallation lets the center check a revision without repeatedly
// transferring plaintext keys. A changed nil value clears the active site.
func PollInstallation(ctx context.Context, socket, revision string) (*Installation, bool, error) {
	client := socketClient(socket)
	defer client.CloseIdleConnections()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://connector/site-access", nil)
	if err != nil {
		return nil, false, err
	}
	if revision != "" {
		req.Header.Set("If-None-Match", `"`+revision+`"`)
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, false, errors.New("site connector unavailable")
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotModified:
		if revision != "" {
			return nil, false, nil
		}
	case http.StatusNoContent, http.StatusNotFound:
		return nil, true, nil
	case http.StatusOK:
		var value Installation
		if json.NewDecoder(io.LimitReader(resp.Body, 65536)).Decode(&value) == nil && value.Revision != "" && value.Access.Version == 1 && time.Now().Before(value.Access.ExpiresAt) {
			if revision == value.Revision {
				return nil, false, nil
			}
			return &value, true, nil
		}
	}
	return nil, false, errors.New("invalid site installation")
}

// ChannelKeys validates independent secrets before any machine route is opened.
func (a Access) ChannelKeys() (map[string][]byte, error) {
	keys := make(map[string][]byte, 3)
	seen := make(map[string]bool, 3)
	for channel, raw := range map[string]string{"web": a.GatewayKey, "mobile": a.MobileKey, "notify": a.NotifyKey} {
		if channel != "web" && raw == "" {
			continue
		}
		key, err := base64.RawURLEncoding.Strict().DecodeString(raw)
		if err != nil || len(key) != 32 || seen[string(key)] || base64.RawURLEncoding.EncodeToString(key) != raw {
			return nil, errors.New("invalid site channel key")
		}
		seen[string(key)] = true
		keys[channel] = key
	}
	return keys, nil
}

// PublicCA returns just the canonical public certificate. A stale page cannot
// accidentally retrieve a replacement site's root using a previous fingerprint.
func (a Access) PublicCA() ([]byte, string, time.Time) {
	block, rest := pem.Decode([]byte(a.IngressCAPEM))
	if block == nil || block.Type != "CERTIFICATE" || len(bytes.TrimSpace(rest)) != 0 {
		return nil, "", time.Time{}
	}
	ca, err := x509.ParseCertificate(block.Bytes)
	if err != nil || !ca.IsCA {
		return nil, "", time.Time{}
	}
	sum := sha256.Sum256(ca.Raw)
	return pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: ca.Raw}), hex.EncodeToString(sum[:]), ca.NotAfter
}
