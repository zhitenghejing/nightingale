package main

import (
	"context"
	"net"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
)

// TestIsolatedGVA exercises a real local GVA fixture, with no VPN process or
// writes to an existing connector. The fixture must issue a disposable code.
func TestIsolatedGVA(t *testing.T) {
	origin := os.Getenv("N9E_TEST_GVA_ORIGIN")
	if origin == "" {
		t.Skip("set N9E_TEST_GVA_ORIGIN for the isolated GVA fixture")
	}
	u, err := url.Parse(origin)
	if err != nil || !net.ParseIP(u.Hostname()).IsLoopback() {
		t.Fatal("requires loopback GVA")
	}
	code, err := os.ReadFile(os.Getenv("N9E_TEST_GVA_CODE_FILE"))
	if err != nil {
		t.Fatal(err)
	}
	if embedded, ok := sitevpn.EnrollmentOrigin(strings.TrimSpace(string(code))); !ok || embedded != origin {
		t.Fatal("fixture code does not match loopback GVA")
	}
	settings := connectorSettings{directory: t.TempDir(), caFile: os.Getenv("N9E_TEST_GVA_CA_FILE"), port: "8443"}
	if settings.caFile == "" {
		t.Fatal("requires isolated GVA CA")
	}
	c, err := newConnector(settings)
	if err != nil {
		t.Fatal(err)
	}
	if problem := c.pair(context.Background(), sitevpn.PairRequest{Code: strings.TrimSpace(string(code))}); problem != "" {
		t.Fatal(problem)
	}
	first := c.installed()
	if first == nil || first.GVAOrigin != origin || first.Access.VPNSubnet == "" {
		t.Fatal("missing site access")
	}
	restarted, err := newConnector(settings)
	if err != nil {
		t.Fatal(err)
	}
	restarted.renewIfDue(context.Background(), first.Access.ExpiresAt.Add(time.Second))
	next := restarted.installed()
	rotate := os.Getenv("N9E_TEST_GVA_FORCE_ROTATION") == "yes"
	if next == nil || restarted.appliedStatus().Problem != "" || first.Access.SiteID != next.Access.SiteID ||
		first.Access.VPNSubnet != next.Access.VPNSubnet || first.Access.ControlTarget != next.Access.ControlTarget || first.Access.IssuerTarget != next.Access.IssuerTarget ||
		first.Access.TenantID != next.Access.TenantID || first.Access.IngressCAPEM != next.Access.IngressCAPEM || first.AgentKeyPEM != next.AgentKeyPEM ||
		first.IngressKeyPEM != next.IngressKeyPEM || (first.Access.AgentCertPEM != next.Access.AgentCertPEM) != rotate || (first.Access.IngressCertPEM != next.Access.IngressCertPEM) != rotate {
		t.Fatal("GVA renewal did not retain site identity and apply the expected certificate lifetime")
	}
}
