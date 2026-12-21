package visiodraw

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	root    = "/app/draw/"
	maxSize = 50 << 20
	header  = 4096
)

// Offline runs the unmodified namespace sandbox in a single-use Linux guest.
// No guest networking, host filesystem sharing, KVM, or container privileges.
// Raw disks carry only the source and a length-prefixed preview. Never mount
// guest-controlled data on the host or interpolate file names into QEMU options.
func Offline(parent context.Context, input, output string) error {
	ext := strings.ToLower(filepath.Ext(input))
	if ext != ".vsd" && ext != ".vsdx" {
		return errors.New("unsupported Visio extension")
	}
	src, err := os.Open(input)
	if err != nil {
		return err
	}
	defer src.Close()
	disk, err := os.CreateTemp(output, "input-")
	if err != nil {
		return err
	}
	defer os.Remove(disk.Name())
	defer disk.Close()
	n, err := io.Copy(disk, io.LimitReader(src, maxSize+1))
	if err != nil {
		return err
	}
	if n < 1 || n > maxSize {
		return errors.New("invalid Visio input length")
	}
	if err := disk.Truncate((n + 511) &^ 511); err != nil {
		return err
	}
	result, err := os.CreateTemp(output, "result-")
	if err != nil {
		return err
	}
	defer os.Remove(result.Name())
	defer result.Close()
	if err := result.Truncate(header + maxSize); err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(parent, 70*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/qemu-system-x86_64",
		"-machine", "pc,accel=tcg", "-cpu", "max", "-smp", "2", "-m", "1024",
		"-nodefaults", "-no-user-config", "-display", "none", "-serial", "null", "-nic", "none", "-monitor", "none", "-no-reboot",
		"-sandbox", "on,obsolete=deny,elevateprivileges=deny,spawn=deny,resourcecontrol=deny",
		"-kernel", root+"kernel", "-initrd", root+"initrd",
		"-append", fmt.Sprintf("console=ttyS0 panic=-1 quiet inputbytes=%d format=%s", n, ext[1:]),
		"-drive", "file="+root+"root.squashfs,format=raw,if=virtio,readonly=on",
		"-drive", "file=/proc/self/fd/3,format=raw,if=virtio,readonly=on",
		"-drive", "file=/proc/self/fd/4,format=raw,if=virtio")
	cmd.ExtraFiles = []*os.File{disk, result}
	cmd.Env = []string{"PATH=/usr/bin:/bin", "HOME=/tmp", "LANG=C.UTF-8"}
	if err := cmd.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return fmt.Errorf("isolated Draw VM: %w", err)
	}
	return readResult(result, output)
}

func readResult(result io.ReaderAt, output string) error {
	var prefix [13]byte
	if _, err := result.ReadAt(prefix[:], 0); err != nil {
		return err
	}
	size, err := strconv.ParseUint(string(prefix[5:]), 10, 32)
	if err != nil || string(prefix[:5]) != "PDF1 " || size < 5 || size > maxSize {
		return errors.New("isolated Draw VM did not publish a bounded PDF")
	}
	var magic [5]byte
	if _, err := result.ReadAt(magic[:], header); err != nil || !bytes.Equal(magic[:], []byte("%PDF-")) {
		return errors.New("invalid isolated Draw output")
	}
	file, err := os.OpenFile(filepath.Join(output, "drawing.pdf"), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	_, err = io.CopyN(file, io.NewSectionReader(result, header, int64(size)), int64(size))
	closeErr := file.Close()
	if err != nil {
		return err
	}
	return closeErr
}
