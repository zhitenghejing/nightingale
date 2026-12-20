package sitevpn

import (
	"context"
	"encoding/base64"
	"net"
	"path/filepath"
	"strings"
	"testing"
)

func TestSocketDiagnostics(t *testing.T) {
	socket := filepath.Join(t.TempDir(), "control.sock")
	check := func(problem string) {
		t.Helper()
		if _, err := Call(context.Background(), socket, nil); err == nil || err.Error() != problem {
			t.Fatalf("expected %s, got %v", problem, err)
		}
	}
	check("connector_missing")
	listener, err := net.ListenUnix("unix", &net.UnixAddr{Name: socket, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	listener.SetUnlinkOnClose(false)
	listener.Close()
	check("connector_stopped")
}

func TestEnrollmentOrigin(t *testing.T) {
	prefix := strings.Repeat("A", 43) + ".v2."
	encode := func(s string) string { return base64.RawURLEncoding.EncodeToString([]byte(s)) }
	good := prefix + encode("https://gva.example.org:443")
	if got, ok := EnrollmentOrigin(good); !ok || got != "https://gva.example.org:443" {
		t.Fatal("valid origin rejected")
	}
	for _, raw := range []string{"", "http://gva", "https://", "https://-a", "https://a/", "https://x@a", "https://a:0", "https://a:65536", "https://a:", "https://a?", "https://a#", "https://a%20", "https://a\\b", "https://a..b", "https://a\n", "https://a/evil"} {
		if ValidEnrollmentCode(prefix + encode(raw)) {
			t.Errorf("accepted invalid origin %q", raw)
		}
	}
	for _, code := range []string{strings.Repeat("A", 43), strings.Repeat("A", 43) + ".dGVzdA", good[1:], good + "=", good + "\n", good + ".x", strings.Repeat("X", 43) + good[43:]} {
		if ValidEnrollmentCode(code) {
			t.Error("accepted malformed code")
		}
	}
}
