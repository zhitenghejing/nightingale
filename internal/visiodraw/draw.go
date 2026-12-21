// Package visiodraw runs the same locked-down converter on Linux and in the offline guest.
package visiodraw

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

func Convert(parent context.Context, office, input, output string) error {
	return convert(parent, office, input, output, false)
}

// Guest also verifies the isolation properties inside the actual bwrap process
// before letting LibreOffice parse a document. A failed check stops the job.
func Guest(input, output string) error {
	return convert(context.Background(), "", input, output, true)
}

func convert(parent context.Context, office, input, output string, guest bool) error {
	bwrap, err := exec.LookPath("bwrap")
	if err != nil {
		return fmt.Errorf("find bubblewrap: %w", err)
	}
	if office == "" {
		office = "soffice"
	}
	office, err = exec.LookPath(office)
	if err != nil {
		return fmt.Errorf("find LibreOffice Draw: %w", err)
	}
	office, err = filepath.EvalSymlinks(office)
	if err != nil {
		return fmt.Errorf("resolve LibreOffice Draw: %w", err)
	}
	if !strings.HasPrefix(office, "/usr/") || strings.HasPrefix(office, "/usr/local/") {
		return errors.New("LibreOffice Draw must be installed under the system /usr directory")
	}
	profile := filepath.Join(filepath.Dir(output), "registrymodifications.xcu")
	const settings = `<oor:items xmlns:oor="http://openoffice.org/2001/registry"><item oor:path="/org.openoffice.Office.Common/Security/Scripting"><prop oor:name="MacroSecurityLevel" oor:op="fuse"><value>3</value></prop></item></oor:items>`
	if err := os.WriteFile(profile, []byte(settings), 0600); err != nil {
		return err
	}
	result, err := os.OpenFile(filepath.Join(output, "drawing.pdf"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(parent, 70*time.Second)
	defer cancel()
	sandboxInput := "/input/" + filepath.Base(input)
	// The sandbox has no writable host paths. Only the resulting PDF is streamed out.
	script := `mkdir -p /tmp/lo/user /tmp/output
cp /profile.xcu /tmp/lo/user/registrymodifications.xcu
"$@" >&2
exec cat /tmp/output/drawing.pdf`
	if guest {
		script = `test "$(id -u)" = 1000
test ! -e /app
test ! -e /dev/vdc
test ! -w /usr
test ! -w /input
grep -Eq '^NoNewPrivs:[[:space:]]+1$' /proc/self/status
grep -Eq '^CapEff:[[:space:]]+0+$' /proc/self/status
test -e /proc/self/ns/net
test "$(wc -l </proc/net/dev)" -le 3
command -v unshare >/dev/null
if unshare -Ur true 2>/dev/null; then exit 1; fi
` + script
	}
	args := []string{"--unshare-all", "--unshare-user", "--die-with-parent", "--new-session", "--disable-userns", "--clearenv",
		"--setenv", "HOME", "/tmp", "--setenv", "PATH", "/usr/bin:/bin", "--setenv", "LANG", "C.UTF-8",
		"--ro-bind", "/usr", "/usr", "--tmpfs", "/usr/local", "--ro-bind", "/bin", "/bin", "--ro-bind", "/lib", "/lib",
		"--ro-bind-try", "/lib64", "/lib64", "--ro-bind-try", "/etc/fonts", "/etc/fonts",
		"--ro-bind-try", "/etc/libreoffice", "/etc/libreoffice", "--proc", "/proc", "--dev", "/dev",
		"--size", "201326592", "--tmpfs", "/tmp", "--dir", "/input", "--ro-bind", input, sandboxInput,
		"--ro-bind", profile, "/profile.xcu", "--remount-ro", "/usr/local", "--remount-ro", "/dev", "--remount-ro", "/", "--chdir", "/tmp",
		"--", "/usr/bin/prlimit", "--fsize=52428800", "--as=3221225472", "--cpu=65",
		"--", "/bin/sh", "-ec", script, "topology-draw", office,
		"-env:UserInstallation=file:///tmp/lo", "--headless", "--nologo", "--nodefault", "--nolockcheck", "--norestore",
		"--infilter=Visio Document", "--convert-to", "pdf:draw_pdf_Export", "--outdir", "/tmp/output", sandboxInput}
	cmd := exec.CommandContext(ctx, bwrap, args...)
	cmd.Stdout = result
	runErr := cmd.Run()
	closeErr := result.Close()
	if runErr != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("isolated LibreOffice Draw: %w", runErr)
	}
	return closeErr
}
