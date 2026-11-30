package main

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"errors"
	"io"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

type vpnSession struct {
	cancel     context.CancelFunc
	done       <-chan error
	generation uint64
	started    time.Time
	relay      context.CancelFunc
}

func (c *connector) start(ctx context.Context, value credential, key *ecdsa.PrivateKey, generation uint64) (*vpnSession, error) {
	profile, err := vpnProfile(value, key)
	if err != nil {
		return nil, err
	}
	if err := writePrivate(c.directory, profileName, profile); err != nil {
		return nil, err
	}
	management := filepath.Join(c.directory, "management.sock")
	if err := os.Remove(management); err != nil && !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	processCtx, cancel := context.WithCancel(ctx)
	process := exec.CommandContext(processCtx, "openvpn", "--config", filepath.Join(c.directory, profileName),
		"--tmp-dir", c.directory, "--management", management, "unix")
	process.Stdout, process.Stderr = os.Stderr, os.Stderr
	process.Cancel = func() error { return process.Process.Signal(syscall.SIGTERM) }
	process.WaitDelay = 4 * time.Second
	if err := process.Start(); err != nil {
		cancel()
		return nil, err
	}
	done := make(chan error, 1)
	go func() { done <- process.Wait() }()
	return &vpnSession{cancel: cancel, done: done, generation: generation, started: time.Now()}, nil
}

func (s *vpnSession) closeRelay() {
	if s.relay != nil {
		s.relay()
		s.relay = nil
	}
}

func (s *vpnSession) stop() {
	s.closeRelay()
	s.cancel()
	<-s.done
}

func (c *connector) setConnectivity(generation uint64, running, connected bool, problem string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if generation == c.generation {
		c.running, c.connected, c.problem = running, connected, problem
	}
}

func (c *connector) supervise(ctx context.Context) {
	ticker := time.NewTicker(2 * time.Second)
	defer ticker.Stop()
	var current *vpnSession
	defer func() {
		if current != nil {
			current.stop()
		}
	}()
	var retry time.Time
	nextRenew := time.Now()
	for {
		value, key, generation := c.snapshot()
		now := time.Now()
		if key != nil && now.After(nextRenew) && time.Until(value.ExpiresAt) < 14*24*time.Hour {
			nextRenew = now.Add(time.Minute)
			go c.renew(ctx)
		}
		if current != nil && (current.generation != generation || !now.Before(value.ExpiresAt)) {
			current.stop()
			current = nil
			retry = time.Time{}
		}
		if current != nil {
			select {
			case <-current.done:
				current.closeRelay()
				current.cancel()
				current = nil
				retry = now.Add(5 * time.Second)
				c.setConnectivity(generation, false, false, "vpn_process_failed")
			default:
			}
		}
		if current == nil && key != nil && now.Before(value.ExpiresAt) && now.After(retry) {
			var err error
			current, err = c.start(ctx, value, key, generation)
			if err != nil {
				retry = now.Add(5 * time.Second)
				c.setConnectivity(generation, false, false, "vpn_process_failed")
			}
		}
		if current != nil {
			problem := ""
			ready := managementConnected(filepath.Join(c.directory, "management.sock"), value.TunnelAddress) && ownsTunnelAddress(value.TunnelAddress)
			if !ready {
				current.closeRelay()
				if now.Sub(current.started) > 30*time.Second {
					problem = "tunnel_unavailable"
				}
			} else if current.relay == nil {
				var err error
				current.relay, err = relay(ctx, net.JoinHostPort(value.TunnelAddress, c.port), c.target)
				if err != nil {
					problem = "relay_unavailable"
				}
			}
			c.setConnectivity(generation, true, current.relay != nil, problem)
		}
		select {
		case <-ctx.Done():
			return
		case <-c.wake:
		case <-ticker.C:
		}
	}
}

func managementConnected(socket, address string) bool {
	conn, err := net.DialTimeout("unix", socket, time.Second)
	if err != nil {
		return false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := io.WriteString(conn, "state\n"); err != nil {
		return false
	}
	reader := bufio.NewScanner(conn)
	last := false
	for reader.Scan() {
		line := reader.Text()
		if line == "END" {
			return last
		}
		if strings.HasPrefix(line, ">") {
			continue
		}
		fields := strings.Split(line, ",")
		if len(fields) >= 4 {
			last = fields[1] == "CONNECTED" && fields[2] == "SUCCESS" && fields[3] == address
		}
	}
	return false
}

func ownsTunnelAddress(address string) bool {
	device, err := net.InterfaceByName(tunnelDevice)
	if err != nil || device.Flags&net.FlagUp == 0 {
		return false
	}
	addresses, err := device.Addrs()
	if err != nil {
		return false
	}
	for _, value := range addresses {
		if prefix, err := netip.ParsePrefix(value.String()); err == nil && prefix.Addr().String() == address {
			return true
		}
	}
	return false
}

func relay(ctx context.Context, address, target string) (context.CancelFunc, error) {
	listener, err := net.Listen("tcp", address)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithCancel(ctx)
	context.AfterFunc(ctx, func() { listener.Close() })
	go acceptRelay(ctx, listener.(*net.TCPListener), target)
	return cancel, nil
}

func acceptRelay(ctx context.Context, listener *net.TCPListener, target string) {
	connections := make(chan struct{}, 128)
	for {
		client, err := listener.AcceptTCP()
		if err != nil {
			return
		}
		select {
		case connections <- struct{}{}:
			go func() {
				defer func() { <-connections }()
				forward(ctx, client, target)
			}()
		default:
			client.Close()
		}
	}
}

func forward(ctx context.Context, client *net.TCPConn, target string) {
	defer client.Close()
	upstream, err := (&net.Dialer{Timeout: 5 * time.Second}).DialContext(ctx, "tcp", target)
	if err != nil {
		return
	}
	defer upstream.Close()
	server := upstream.(*net.TCPConn)
	stop := context.AfterFunc(ctx, func() { client.Close(); server.Close() })
	defer stop()
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(server, client)
		_ = server.CloseWrite()
		close(done)
	}()
	_, _ = io.Copy(client, server)
	_ = client.CloseWrite()
	<-done
}
