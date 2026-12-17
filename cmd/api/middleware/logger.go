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
		path := loggedPath(c.Path())
		method := c.Method()
		realIP := ClientIP(c)

		// Never the body: specs, secrets, certificates, sign-ins and
		// settings all carry secret values
		logger.Info(fmt.Sprintf("--> %s %s [IP: %s]", method, path, realIP))
		return logRest(c, method, path, realIP, start)
	}
}

// loggedPath is a path without the join or invite token it may hold.
func loggedPath(path string) string {
	lower := strings.ToLower(path)
	if i := strings.Index(lower, "/join/dkj_"); i >= 0 {
		return path[:i] + "/join/dkj_…"
	}
	const invite = "/api/auth/invite/"
	if strings.HasPrefix(lower, invite) && len(path) > len(invite) {
		return path[:len(invite)] + "…"
	}
	return path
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
