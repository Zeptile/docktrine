package main

import (
	"bytes"
	"context"
	"io"
	"net"
	"testing"
	"time"
)

// upstreamNames answers every query with itself, marked as an answer, but
// not those that contain "silent".
func upstreamNames(t *testing.T) string {
	t.Helper()
	udp, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := net.Listen("tcp4", udp.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udp.Close(); tcp.Close() })
	go func() {
		buf := make([]byte, 64<<10)
		for {
			n, from, err := udp.ReadFrom(buf)
			if err != nil {
				return
			}
			if bytes.Contains(buf[:n], []byte("silent")) {
				continue
			}
			buf[2] |= 0x80
			udp.WriteTo(buf[:n], from)
		}
	}()
	go func() {
		for {
			c, err := tcp.Accept()
			if err != nil {
				return
			}
			go func() { defer c.Close(); io.Copy(c, c) }()
		}
	}()
	return udp.LocalAddr().String()
}

func TestNames(t *testing.T) {
	upstream := upstreamNames(t)
	// A port that was free a moment ago
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := l.Addr().String()
	l.Close()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- serveNames(ctx, addr, upstream) }()
	for i := 0; ; i++ {
		c, err := net.Dial("tcp4", addr)
		if err == nil {
			c.Close()
			break
		}
		if i == 100 {
			t.Fatal(err)
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err := checkNames(addr); err != nil {
		t.Errorf("check: %v", err)
	}

	// One that gets no answer doesn't hold up another
	quiet, err := net.Dial("udp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer quiet.Close()
	quiet.Write([]byte("silent query"))
	answer, err := askNames(addr, []byte("\x01\x02\x00 a query"))
	if err != nil || string(answer) != "\x01\x02\x80 a query" {
		t.Errorf("udp: %q %v", answer, err)
	}

	c, err := net.Dial("tcp4", addr)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	long := bytes.Repeat([]byte("x"), 100<<10)
	go func() { c.Write(long); c.(*net.TCPConn).CloseWrite() }()
	if got, err := io.ReadAll(c); err != nil || !bytes.Equal(got, long) {
		t.Errorf("tcp: %d bytes, %v", len(got), err)
	}

	cancel()
	select {
	case err := <-done:
		if err != nil {
			t.Errorf("stopped with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Error("it doesn't stop")
	}
}
