package middleware

import (
	"bytes"
	"io"
	"net/http/httptest"
	"testing"

	"github.com/gofiber/fiber/v2"
)

// A registry upload must reach its handler still streaming: the request
// logger reading it whole held every layer of a push in memory at once,
// which got the server OOM-killed mid-push on small machines.
func TestRequestLoggerLeavesRegistryUploadsStreaming(t *testing.T) {
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: BodyLimit})
	app.Use(LimitBody(BodyLimit))
	app.Use(RequestLogger())

	layer := bytes.Repeat([]byte{0xab}, 16<<20) // larger than BodyLimit
	var streamed bool
	var got int64
	app.Patch("/v2/app/blobs/uploads/:id", func(c *fiber.Ctx) error {
		streamed = c.Request().IsBodyStream()
		n, err := io.Copy(io.Discard, c.Context().RequestBodyStream())
		got = n
		if err != nil {
			return err
		}
		return c.SendStatus(202)
	})

	req := httptest.NewRequest("PATCH", "/v2/app/blobs/uploads/abc", bytes.NewReader(layer))
	resp, err := app.Test(req, -1)
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != 202 {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if !streamed {
		t.Error("the upload's body was read into memory before the registry handler")
	}
	if got != int64(len(layer)) {
		t.Errorf("handler read %d bytes, want %d", got, len(layer))
	}
}

// Everything else still gets its body whole, for the debug log and handlers.
func TestRequestLoggerKeepsAPIBodies(t *testing.T) {
	app := fiber.New(fiber.Config{StreamRequestBody: true, BodyLimit: BodyLimit})
	app.Use(LimitBody(BodyLimit))
	app.Use(RequestLogger())
	app.Post("/api/apps", func(c *fiber.Ctx) error { return c.Send(c.Body()) })

	resp, err := app.Test(httptest.NewRequest("POST", "/api/apps", bytes.NewReader([]byte(`{"a":1}`))))
	if err != nil {
		t.Fatal(err)
	}
	out, _ := io.ReadAll(resp.Body)
	if string(out) != `{"a":1}` {
		t.Errorf("body = %q", out)
	}
}
