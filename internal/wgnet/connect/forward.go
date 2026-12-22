package connect

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/netip"
	"sync"
	"time"
)

// Dialer opens a connection to a service through the tunnel. The CLI's
// changes when it makes a new device after losing the old one, so
// forwarders ask for it at every connection.
type Dialer func(ctx context.Context, network string, to netip.AddrPort) (net.Conn, error)

// UDPIdle is how long a UDP "connection" (a local client's address) lasts
// without a packet either way.
const UDPIdle = 2 * time.Minute

// Forward carries one local port to a service's port.
type Forward struct {
	// The service's name and port, for messages
	Name string
	// tcp or udp
	Network string
	Remote  netip.AddrPort
	Local   netip.AddrPort

	ln  net.Listener
	pc  *net.UDPConn
	mu  sync.Mutex
	udp map[string]net.Conn
	wg  sync.WaitGroup
}

// Listen takes the local port, before anything is added to the network, so
// a taken port fails at once. Local's port 0 picks a free one.
func (f *Forward) Listen() error {
	var err error
	if f.Network == "udp" {
		f.pc, err = net.ListenUDP("udp", net.UDPAddrFromAddrPort(f.Local))
		if err == nil {
			f.Local = f.pc.LocalAddr().(*net.UDPAddr).AddrPort()
		}
	} else {
		f.ln, err = net.Listen("tcp", f.Local.String())
		if err == nil {
			f.Local = f.ln.Addr().(*net.TCPAddr).AddrPort()
		}
	}
	if err != nil {
		return fmt.Errorf("%s/%s: %w", f.Local, f.Network, err)
	}
	return nil
}

// Serve carries connections until Close; report hears of those that
// couldn't be opened.
func (f *Forward) Serve(dial Dialer, report func(error)) {
	if f.Network == "udp" {
		f.serveUDP(dial, report)
		return
	}
	for {
		c, err := f.ln.Accept()
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			report(err)
			time.Sleep(100 * time.Millisecond)
			continue
		}
		f.wg.Add(1)
		go func() {
			defer f.wg.Done()
			f.carryTCP(c, dial, report)
		}()
	}
}

func (f *Forward) carryTCP(c net.Conn, dial Dialer, report func(error)) {
	defer c.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	remote, err := dial(ctx, "tcp", f.Remote)
	cancel()
	if err != nil {
		report(fmt.Errorf("%s: %w", f.Name, err))
		return
	}
	defer remote.Close()
	done := make(chan struct{}, 2)
	pipe := func(dst, src net.Conn) {
		io.Copy(dst, src)
		// Pass the end on, so a client waiting for the answer gets it
		if cw, ok := dst.(interface{ CloseWrite() error }); ok {
			cw.CloseWrite()
		} else {
			dst.Close()
		}
		done <- struct{}{}
	}
	go pipe(remote, c)
	go pipe(c, remote)
	<-done
	<-done
}

func (f *Forward) serveUDP(dial Dialer, report func(error)) {
	f.mu.Lock()
	f.udp = map[string]net.Conn{}
	f.mu.Unlock()
	buf := make([]byte, 65535)
	for {
		n, from, err := f.pc.ReadFromUDPAddrPort(buf)
		if err != nil {
			if errors.Is(err, net.ErrClosed) {
				return
			}
			report(err)
			continue
		}
		key := from.String()
		f.mu.Lock()
		remote := f.udp[key]
		f.mu.Unlock()
		if remote == nil {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			remote, err = dial(ctx, "udp", f.Remote)
			cancel()
			if err != nil {
				report(fmt.Errorf("%s: %w", f.Name, err))
				continue
			}
			f.mu.Lock()
			f.udp[key] = remote
			f.mu.Unlock()
			f.wg.Add(1)
			go func() {
				defer f.wg.Done()
				f.answerUDP(remote, from, key)
			}()
		}
		remote.SetReadDeadline(time.Now().Add(UDPIdle))
		if _, err := remote.Write(buf[:n]); err != nil {
			report(fmt.Errorf("%s: %w", f.Name, err))
		}
	}
}

// answerUDP sends the service's answers back to the local client until
// the exchange has been idle for UDPIdle.
func (f *Forward) answerUDP(remote net.Conn, to netip.AddrPort, key string) {
	defer func() {
		f.mu.Lock()
		delete(f.udp, key)
		f.mu.Unlock()
		remote.Close()
	}()
	buf := make([]byte, 65535)
	for {
		remote.SetReadDeadline(time.Now().Add(UDPIdle))
		n, err := remote.Read(buf)
		if err != nil {
			return
		}
		if _, err := f.pc.WriteToUDPAddrPort(buf[:n], to); err != nil {
			return
		}
	}
}

// Close frees the local port and ends the connections it carries.
func (f *Forward) Close() {
	if f.ln != nil {
		f.ln.Close()
	}
	if f.pc != nil {
		f.pc.Close()
		f.mu.Lock()
		for _, c := range f.udp {
			c.Close()
		}
		f.mu.Unlock()
	}
}
