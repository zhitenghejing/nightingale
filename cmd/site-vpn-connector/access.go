package main

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"

	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"net/http"
	"net/netip"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
	"github.com/google/uuid"
)

func newSigningKey(raw string) (*ecdsa.PrivateKey, string, error) {
	if raw != "" {
		block, rest := pem.Decode([]byte(raw))
		if block != nil && block.Type == "EC PRIVATE KEY" && len(rest) == 0 {
			key, err := x509.ParseECPrivateKey(block.Bytes)
			if err == nil && key.Curve == elliptic.P256() {
				return key, raw, nil
			}
		}
		return nil, "", errors.New("invalid site key")
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, "", err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return nil, "", err
	}
	return key, string(pem.EncodeToMemory(&pem.Block{Type: "EC PRIVATE KEY", Bytes: der})), nil
}

func validUUID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id != uuid.Nil && id.String() == value
}

func lanOrigin(value string) bool {
	u, err := url.Parse(value)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || value != u.Scheme+"://"+u.Host || strings.HasSuffix(u.Host, ":") || u.Port() != "" && !portOK(u.Port()) {
		return false
	}
	ip, err := netip.ParseAddr(u.Hostname())
	return err == nil && ip.Is4() && ip.IsPrivate()
}

func issuerURL(value string) bool {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || sitevpn.NormalizeOrigin("https://"+u.Host) == "" || value != "https://"+u.Host+u.Path ||
		strings.Contains(u.Path, "..") || strings.Contains(u.Path, "//") {
		return false
	}
	// Only the two exact production issuer URLs may use the gva realm.
	if value != "https://auth.ztservice.cn:2443/realms/gva" &&
		value != "https://auth.zhiteng.net/realms/gva" && !strings.HasSuffix(u.Path, "/realms/gva-local") {
		return false
	}
	_, err = netip.ParseAddr(u.Hostname())
	return err != nil
}

func validLeaf(caPEM, leafPEM, cn string, usage x509.ExtKeyUsage, key *ecdsa.PrivateKey, at, expires time.Time) (*x509.Certificate, bool) {
	root, err := certificate(caPEM)
	if err != nil || !root.IsCA || expires.After(root.NotAfter) {
		return nil, false
	}
	leaf, err := certificate(leafPEM)
	if err != nil || leaf.IsCA || leaf.Subject.CommonName != cn || !leaf.NotAfter.Equal(expires) ||
		len(leaf.ExtKeyUsage) != 1 || leaf.ExtKeyUsage[0] != usage || len(leaf.UnknownExtKeyUsage) != 0 || !key.PublicKey.Equal(leaf.PublicKey) {
		return nil, false
	}
	pool := x509.NewCertPool()
	pool.AddCert(root)
	_, err = leaf.Verify(x509.VerifyOptions{Roots: pool, CurrentTime: at, KeyUsages: []x509.ExtKeyUsage{usage}})
	return leaf, err == nil
}

func (v credential) validAccess(vpn *ecdsa.PrivateKey, now time.Time, requireUnexpired bool) bool {
	a := v.SiteAccess
	if a == nil {
		return v.AgentKeyPEM == "" && v.IngressKeyPEM == ""
	}
	_, err := a.ChannelKeys()
	if !validVPNRoutes(*a, v.TunnelAddress) || a.Version != 1 || !validUUID(a.SiteID) || !validUUID(a.TenantID) || a.SiteID == v.SiteID ||
		!lanOrigin(a.LocalOrigin) || a.RemoteOrigin == "" || sitevpn.NormalizeOrigin(a.RemoteOrigin) != a.RemoteOrigin ||
		a.ControlOrigin == "" || sitevpn.NormalizeOrigin(a.ControlOrigin) != a.ControlOrigin || !issuerURL(a.Issuer) ||
		err != nil || a.ExpiresAt.After(v.ExpiresAt) || v.AgentKeyPEM == "" || v.IngressKeyPEM == "" ||
		!now.Before(a.ExpiresAt) && requireUnexpired {
		return false
	}
	if !now.Before(a.ExpiresAt) {
		now = a.ExpiresAt.Add(-time.Second)
	}
	remote, _ := url.Parse(a.RemoteOrigin)
	issuer, _ := url.Parse(a.Issuer)
	if _, err := netip.ParseAddr(remote.Hostname()); err == nil || strings.EqualFold(remote.Hostname(), issuer.Hostname()) {
		return false
	}
	agent, _, err := newSigningKey(v.AgentKeyPEM)
	if err != nil || agent.Equal(vpn) {
		return false
	}
	ingress, _, err := newSigningKey(v.IngressKeyPEM)
	if err != nil || ingress.Equal(vpn) || ingress.Equal(agent) {
		return false
	}
	if _, ok := validLeaf(a.ControlCAPEM, a.AgentCertPEM, "gva-agent-"+a.SiteID, x509.ExtKeyUsageClientAuth, agent, now, a.ExpiresAt); !ok {
		return false
	}
	leaf, ok := validLeaf(a.IngressCAPEM, a.IngressCertPEM, "n9e-"+a.SiteID, x509.ExtKeyUsageServerAuth, ingress, now, a.ExpiresAt)
	return ok && slices.Contains(leaf.DNSNames, remote.Hostname()) && leaf.VerifyHostname(v.TunnelAddress) == nil &&
		strings.TrimSpace(a.ControlCAPEM) != strings.TrimSpace(a.IngressCAPEM)
}

func (v credential) expiredRoot(now time.Time) bool {
	a := v.SiteAccess
	if a == nil || now.Before(a.ExpiresAt) {
		return false
	}
	ca, err := certificate(a.IngressCAPEM)
	return err != nil || !now.Before(ca.NotAfter)
}

func (v credential) renewAt() time.Time {
	expiry := v.ExpiresAt
	if a := v.SiteAccess; a != nil && a.ExpiresAt.Before(expiry) {
		expiry = a.ExpiresAt
	}
	return expiry.Add(-14 * 24 * time.Hour)
}

func (v credential) matches(prior credential) bool {
	if prior.SiteID != v.SiteID {
		return false
	}
	old, next := prior.SiteAccess, v.SiteAccess
	// A new ingress CA changes browser trust and requires an explicit pairing.
	return old == nil || next != nil && old.SiteID == next.SiteID && old.TenantID == next.TenantID && old.Issuer == next.Issuer &&
		(old.VPNSubnet == "" || next.VPNSubnet != "") &&
		strings.TrimSpace(old.IngressCAPEM) == strings.TrimSpace(next.IngressCAPEM)
}

func (v credential) installation() *sitevpn.Installation {
	if v.SiteAccess == nil || !time.Now().Before(v.SiteAccess.ExpiresAt) {
		return nil
	}
	inst := &sitevpn.Installation{GVAOrigin: v.GVAOrigin, Access: *v.SiteAccess, AgentKeyPEM: v.AgentKeyPEM, IngressKeyPEM: v.IngressKeyPEM}
	raw, _ := json.Marshal(inst)
	sum := sha256.Sum256(raw)
	inst.Revision = hex.EncodeToString(sum[:])
	return inst
}

func (c *connector) installed() *sitevpn.Installation {
	active, _ := c.activeAccess()
	return active
}

func (c *connector) siteAccess(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	value := c.installed()
	if value == nil {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	etag := `"` + value.Revision + `"`
	w.Header().Set("ETag", etag)
	if r.Header.Get("If-None-Match") == etag {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_ = json.NewEncoder(w).Encode(value)
}
