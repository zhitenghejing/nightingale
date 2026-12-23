// Offline image readiness check. Use the same UID and converter as the app.
package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"

	"github.com/ccfos/nightingale/v6/internal/visiodraw"
)

func check() error {
	if os.Getuid() != 1000 || os.Getgid() != 1000 || os.Getenv("N9E_TOPOLOGY_SANDBOX") != "offline-vm" {
		return errors.New("expected offline-vm and uid/gid 1000")
	}
	for _, tool := range []string{"bwrap", "prlimit", "soffice", "node", "pdftotext", "qemu-system-x86_64"} {
		if _, err := exec.LookPath(tool); err != nil {
			return err
		}
	}
	out, err := os.MkdirTemp("", "draw-check-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(out)
	if err := visiodraw.Offline(context.Background(), "/app/draw/alpha.vsdx", out); err != nil {
		return err
	}
	text, err := exec.Command("pdftotext", out+"/drawing.pdf", "-").Output()
	if err != nil || !bytes.Contains(text, []byte("ALPHA-1")) || !bytes.Contains(text, []byte("ALPHA-2")) {
		return errors.New("invalid preview content")
	}
	return nil
}

func main() {
	if err := check(); err != nil {
		fmt.Fprintln(os.Stderr, "Draw check failed:", err)
		os.Exit(1)
	}
	fmt.Println("Draw check OK: uid 1000, isolated guest + bubblewrap, VSDX to PDF")
}
