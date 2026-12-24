package managed_test

import (
	"os"
	"testing"

	"github.com/Zeptile/docktrine/internal/managed"
	"github.com/Zeptile/docktrine/internal/managed/postgres"
)

// These run against the local Docker, with real PostgreSQL.
func TestDocker(t *testing.T) {
	if os.Getenv("DOCKTRINE_DATABASE_TEST") == "" {
		t.Skip("set DOCKTRINE_DATABASE_TEST=1 to run PostgreSQL on the local Docker")
	}
	managed.RunDockerTests(t, postgres.New())
}
