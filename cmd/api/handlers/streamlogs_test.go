package handlers

import (
	"context"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"github.com/gofiber/fiber/v2"
)

// streaming serves one log on a real connection: fiber's own test helper has
// none to close.
func streaming(t *testing.T, write func(ctx context.Context, w io.Writer) error) (string, context.Context) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	app := fiber.New(fiber.Config{DisableStartupMessage: true})
	app.Get("/logs", func(c *fiber.Ctx) error {
		streamLogs(c, ctx, cancel, func(w io.Writer) error { return write(ctx, w) })
		return nil
	})
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	go app.Listener(ln)
	t.Cleanup(func() { cancel(); app.Shutdown() })
	return "http://" + ln.Addr().String() + "/logs", ctx
}

// A log that says nothing more must not go on for a client that left.
func TestQuietLogEndsWhenTheClientLeaves(t *testing.T) {
	url, ctx := streaming(t, func(ctx context.Context, w io.Writer) error {
		io.WriteString(w, "ready\n")
		w.(interface{ Flush() error }).Flush()
		<-ctx.Done()
		return ctx.Err()
	})
	resp, err := http.Get(url)
	if err != nil {
		t.Fatal(err)
	}
	line := make([]byte, 6)
	if _, err := io.ReadFull(resp.Body, line); err != nil || string(line) != "ready\n" {
		t.Fatalf("got %q, %v", line, err)
	}
	select {
	case <-ctx.Done():
		t.Fatal("ended while the client was reading")
	case <-time.After(200 * time.Millisecond):
	}
	resp.Body.Close()
	select {
	case <-ctx.Done():
	case <-time.After(5 * time.Second):
		t.Fatal("still going after the client left")
	}
}

func TestLogThatEnds(t *testing.T) {
	url, _ := streaming(t, func(_ context.Context, w io.Writer) error {
		_, err := io.WriteString(w, "one\ntwo\n")
		return err
	})
	for range 3 {
		resp, err := http.Get(url)
		if err != nil {
			t.Fatal(err)
		}
		out, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || string(out) != "one\ntwo\n" {
			t.Fatalf("got %q, %v", out, err)
		}
	}
}
