package userspace

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Zeptile/docktrine/internal/logger"
)

// The socket `docktrine-api net-dial` connects through. Protocol: the
// client sends one line, "host:port\n"; the server answers "ok\n" and joins
// the connection to a TCP connection through the stack, or answers
// "error: ...\n" and closes.

// SocketName is the socket's file name in Docktrine's ssh directory, which
// only root (Docktrine's user) can open.
const SocketName = "net.sock"

// SocketPath is where Serve listens, under dataPath.
func SocketPath(dataPath string) string {
	return filepath.Join(dataPath, "ssh", SocketName)
}

// Serve accepts net-dial connections on path until ctx is done.
func (m *Manager) Serve(ctx context.Context, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	// A socket left by a server that didn't stop cleanly
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	l, err := net.Listen("unix", path)
	if err != nil {
		return err
	}
	if err := os.Chmod(path, 0o600); err != nil {
		l.Close()
		return err
	}
	go func() {
		<-ctx.Done()
		l.Close()
	}()
	for {
		c, err := l.Accept()
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			return err
		}
		go m.serveConn(ctx, c)
	}
}

func (m *Manager) serveConn(ctx context.Context, c net.Conn) {
	defer c.Close()
	c.SetReadDeadline(time.Now().Add(10 * time.Second))
	r := bufio.NewReader(c)
	line, err := r.ReadString('\n')
	if err != nil {
		return
	}
	c.SetReadDeadline(time.Time{})
	addr := strings.TrimSpace(line)

	dctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	remote, err := m.Dial(dctx, addr)
	cancel()
	if err != nil {
		fmt.Fprintf(c, "error: %s\n", strings.ReplaceAll(err.Error(), "\n", " "))
		return
	}
	defer remote.Close()
	if _, err := io.WriteString(c, "ok\n"); err != nil {
		return
	}
	// Bytes the client sent after its line are already buffered in r
	join(c, r, remote)
}

type closeWriter interface{ CloseWrite() error }

// join copies both ways until both sides are done, passing on half-closes
// (ssh's ProxyCommand closes its stdin before reading the last reply).
func join(local net.Conn, localR io.Reader, remote net.Conn) {
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		io.Copy(remote, localR)
		if cw, ok := remote.(closeWriter); ok {
			cw.CloseWrite()
		} else {
			remote.Close()
		}
	}()
	go func() {
		defer wg.Done()
		io.Copy(local, remote)
		if cw, ok := local.(closeWriter); ok {
			cw.CloseWrite()
		} else {
			local.Close()
		}
	}()
	wg.Wait()
}

// NetDial is `docktrine-api net-dial`: it connects to host:port through
// Docktrine's stack via the socket and joins the connection to stdin and
// stdout, for ssh's ProxyCommand.
func NetDial(socket, host, port string, stdin io.Reader, stdout io.Writer) error {
	c, err := net.DialTimeout("unix", socket, 5*time.Second)
	if err != nil {
		return fmt.Errorf("Docktrine's network socket: %w (is Docktrine running, and on the WireGuard network?)", err)
	}
	defer c.Close()
	if _, err := fmt.Fprintf(c, "%s\n", net.JoinHostPort(host, port)); err != nil {
		return err
	}
	r := bufio.NewReader(c)
	reply, err := r.ReadString('\n')
	if err != nil {
		return fmt.Errorf("Docktrine's network socket closed: %w", err)
	}
	reply = strings.TrimSpace(reply)
	if reply != "ok" {
		return errors.New(strings.TrimPrefix(reply, "error: "))
	}
	uc := c.(*net.UnixConn)
	done := make(chan struct{})
	go func() {
		io.Copy(uc, stdin)
		uc.CloseWrite()
	}()
	go func() {
		io.Copy(stdout, r)
		close(done)
	}()
	<-done
	return nil
}

// LogServe runs Serve and logs why it stopped, for main.
func (m *Manager) LogServe(ctx context.Context, path string) {
	if err := m.Serve(ctx, path); err != nil {
		logger.Warn("WireGuard (Docktrine): net-dial socket: " + err.Error())
	}
}
