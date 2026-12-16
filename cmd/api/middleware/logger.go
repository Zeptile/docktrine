package middleware

import (
	"fmt"
	"strings"
	"time"

	"github.com/Zeptile/docktrine/internal/logger"
	"github.com/gofiber/fiber/v2"
)

func RequestLogger() fiber.Handler {
	return func(c *fiber.Ctx) error {
		start := time.Now()
		path := c.Path()
		method := c.Method()
		// Join tokens are in the path; keep them out of the log
		if i := strings.Index(path, "/join/dkj_"); i >= 0 {
			path = path[:i] + "/join/dkj_…"
		}

		ip := c.IP()

		// X-REAL-IP > X-FORWARDED-FOR > IP
		// - GBF 2024-12-03
		realIP := c.Get("X-Real-IP", c.Get("X-Forwarded-For", ip))

		logger.Info(fmt.Sprintf("--> %s %s [IP: %s]", method, path, realIP))

		// Bodies of secrets and MCP calls (which can set secrets) carry
		// secret values; sign-ins, invites and password changes carry
		// passwords; imports carry another tool's access token. Registry
		// uploads (and any other streamed body) are never read here:
		// c.Body() would pull a whole image layer into memory before the
		// registry could stream it to disk
		if IsRegistryPath(c.Path()) || c.Request().IsBodyStream() {
			return logRest(c, method, path, realIP, start)
		}
		body := string(c.Body())
		if len(body) > 0 && path != "/mcp" && !strings.Contains(path, "/secrets") &&
			!strings.HasPrefix(path, "/api/auth") && !strings.HasPrefix(path, "/api/me") &&
			!strings.HasPrefix(path, "/api/import") {
			logger.Debug(fmt.Sprintf("Request Body: %s", body))
		}

		return logRest(c, method, path, realIP, start)
	}
}

// logRest runs the rest of the chain and logs how it answered.
func logRest(c *fiber.Ctx, method, path, realIP string, start time.Time) error {
	err := c.Next()

	duration := time.Since(start)

	status := c.Response().StatusCode()

	if err != nil {
		logger.Error(err, fmt.Sprintf("<-- %s %s %d %v [IP: %s]", method, path, status, duration, realIP))
	} else {
		logger.Info(fmt.Sprintf("<-- %s %s %d %v [IP: %s]", method, path, status, duration, realIP))
	}

	return err
}
