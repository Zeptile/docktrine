package commands

import (
	"strings"
	"testing"
	"time"

	"github.com/Zeptile/docktrine/internal/lb"
)

func TestAddAndRemoveLimits(t *testing.T) {
	minute := lb.Duration(time.Minute)
	signIn := lb.RateLimit{Preset: lb.PresetSignIn}
	api := lb.RateLimit{Path: "/api", Requests: 300, Per: minute, Mode: "detect"}
	limits, err := addLimit(nil, signIn)
	if err == nil {
		limits, err = addLimit(limits, api)
	}
	if err != nil {
		t.Fatal(err)
	}
	// Same path, methods and time: changed where it is. Another time: added
	limits, err = addLimit(limits, lb.RateLimit{Path: "/LOGIN/", Methods: []string{"post"}, Requests: 5, Per: minute, Mode: "block"})
	if err == nil {
		limits, err = addLimit(limits, lb.RateLimit{Path: "/api", Requests: 5000, Per: lb.Duration(time.Hour), Mode: "block"})
	}
	if got := lb.DescribeRateLimits(limits); err != nil || got != "POST /LOGIN: 5 in 1m, block; /api: 300 in 1m, detect; /api: 5000 in 1h, block" {
		t.Fatalf("%s %v", got, err)
	}
	if _, err := addLimit(limits, lb.RateLimit{Path: "api", Requests: 1, Per: minute, Mode: "block"}); err == nil {
		t.Error("a path without / was taken")
	}

	if _, err := removeLimit(limits, lb.RateLimit{Path: "/api"}); err == nil || !strings.Contains(err.Error(), "--per") {
		t.Errorf("two limits on the path: %v", err)
	}
	if _, err := removeLimit(limits, lb.RateLimit{}); err == nil || !strings.Contains(err.Error(), "every path") {
		t.Errorf("no such limit: %v", err)
	}
	left, err := removeLimit(limits, lb.RateLimit{Path: "/api", Per: minute})
	if err == nil {
		left, err = removeLimit(left, lb.RateLimit{Path: "/login/"})
	}
	if got := lb.DescribeRateLimits(left); err != nil || got != "/api: 5000 in 1h, block" {
		t.Errorf("%s %v", got, err)
	}
	if len(limits) != 3 {
		t.Error("removing changed the route's own list")
	}
}
