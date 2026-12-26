package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os/signal"
	"syscall"
	"time"
)

// `docktrine-wg names`: DNS for containers in gVisor. Docker answers names
// on 127.0.0.11, inside each container's network namespace, which gVisor's
// own network stack doesn't reach. This runs as an ordinary container on the
// environment's network and passes what it's asked on to its own 127.0.0.11,
// so it knows the names of that network, and public ones. It has no
// capabilities, mounts or state. Design:
// docs/plans/container-security.md, "Sandbox".

const (
	dockerDNS = "127.0.0.11:53"
	// At once; more wait for these
	namesQueries = 256
	namesTimeout = 10 * time.Second
)

// serveNames answers on addr, UDP and TCP, with what upstream says.
func serveNames(ctx context.Context, addr, upstream string) error {
	udp, err := net.ListenPacket("udp4", addr)
	if err != nil {
		return err
	}
	defer udp.Close()
	// The same port, also when addr leaves the choice to the system
	tcp, err := net.Listen("tcp4", udp.LocalAddr().String())
	if err != nil {
		return err
	}
	defer tcp.Close()
	log.Printf("passing names on from %s to %s", udp.LocalAddr(), upstream)

	stop := context.AfterFunc(ctx, func() { udp.Close(); tcp.Close() })
	defer stop()
	failed := make(chan error, 2)
	go func() { failed <- namesUDP(udp, upstream) }()
	go func() { failed <- namesTCP(tcp, upstream) }()
	err = <-failed
	if ctx.Err() != nil {
		return nil
	}
	return err
}

func namesUDP(conn net.PacketConn, upstream string) error {
	slots := make(chan struct{}, namesQueries)
	buf := make([]byte, 64<<10)
	for {
		n, from, err := conn.ReadFrom(buf)
		if errors.Is(err, net.ErrClosed) {
			return err
		}
		if err != nil {
			continue
		}
		query := append([]byte(nil), buf[:n]...)
		slots <- struct{}{}
		go func() {
			defer func() { <-slots }()
			if answer, err := askNames(upstream, query); err == nil {
				conn.WriteTo(answer, from)
			}
		}()
	}
}

// askNames sends one query over UDP and waits for its answer. The socket is
// connected and used once, so nothing else's answer arrives on it.
func askNames(upstream string, query []byte) ([]byte, error) {
	c, err := net.DialTimeout("udp4", upstream, namesTimeout)
	if err != nil {
		return nil, err
	}
	defer c.Close()
	c.SetDeadline(time.Now().Add(namesTimeout))
	if _, err := c.Write(query); err != nil {
		return nil, err
	}
	buf := make([]byte, 64<<10)
	n, err := c.Read(buf)
	return buf[:n], err
}

func namesTCP(l net.Listener, upstream string) error {
	slots := make(chan struct{}, namesQueries)
	for {
		c, err := l.Accept()
		if errors.Is(err, net.ErrClosed) {
			return err
		}
		if err != nil {
			// Out of file descriptors, say
			time.Sleep(100 * time.Millisecond)
			continue
		}
		slots <- struct{}{}
		go func() {
			defer func() { <-slots }()
			defer c.Close()
			up, err := net.DialTimeout("tcp4", upstream, namesTimeout)
			if err != nil {
				return
			}
			defer up.Close()
			until := time.Now().Add(namesTimeout)
			c.SetDeadline(until)
			up.SetDeadline(until)
			go func() {
				io.Copy(up, c)
				up.(*net.TCPConn).CloseWrite()
			}()
			io.Copy(c, up)
		}()
	}
}

// checkNames asks the forwarder at addr for a name, and is happy with any
// answer to it: that there's no such name is one too.
func checkNames(addr string) error {
	// A query for the A records of "localhost"
	query := []byte("\x64\x6e\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x09localhost\x00\x00\x01\x00\x01")
	answer, err := askNames(addr, query)
	if err != nil {
		return err
	}
	if len(answer) < 12 || answer[0] != query[0] || answer[1] != query[1] || answer[2]&0x80 == 0 {
		return errors.New("it didn't answer as a DNS server")
	}
	return nil
}

// namesCommand is `docktrine-wg names [check]`.
func namesCommand(args []string) error {
	switch {
	case len(args) == 0:
		ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
		defer stop()
		return serveNames(ctx, ":53", envOr("DOCKTRINE_NAMES_UPSTREAM", dockerDNS))
	case len(args) == 1 && args[0] == "check":
		return checkNames("127.0.0.1:53")
	}
	return fmt.Errorf("usage: docktrine-wg names [check]")
}
