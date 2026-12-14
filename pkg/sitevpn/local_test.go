package sitevpn

import (
	"context"
	"net"
	"path/filepath"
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
