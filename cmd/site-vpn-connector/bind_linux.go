package main

import (
	"syscall"

	"golang.org/x/sys/unix"
)

func bindTunnel(_, _ string, conn syscall.RawConn) error {
	var bindErr error
	if err := conn.Control(func(fd uintptr) { bindErr = unix.BindToDevice(int(fd), tunnelDevice) }); err != nil {
		return err
	}
	return bindErr
}
