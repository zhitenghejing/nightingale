//go:build !linux

package main

import (
	"errors"
	"syscall"
)

func bindTunnel(_, _ string, _ syscall.RawConn) error {
	return errors.New("VPN interface binding requires Linux")
}
