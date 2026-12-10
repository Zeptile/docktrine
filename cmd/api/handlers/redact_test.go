package handlers

import (
	"strings"
	"testing"

	"github.com/Zeptile/docktrine/internal/manifest"
)

func TestRedactSpec(t *testing.T) {
	spec := &manifest.Spec{
		App: "shop", Environment: "prod",
		Env: map[string]string{"DATABASE_URL": "postgres://u:hunter2@db/shop"},
		Compose: `services:
  api:
    image: shop
    environment:
      - STRIPE_SECRET_KEY=sk_live_abc
      - PLAIN
  worker:
    image: shop
    environment:
      JWT_SECRET: topsecret
      PORT: 3000
configs:
  conf:
    content: |
      password = swordfish
`,
	}
	out := redactSpec(spec)
	for _, leaked := range []string{"hunter2", "sk_live_abc", "topsecret", "swordfish", "3000"} {
		if strings.Contains(out.Compose, leaked) || strings.Contains(out.Env["DATABASE_URL"], leaked) {
			t.Errorf("%q leaked:\n%s", leaked, out.Compose)
		}
	}
	for _, kept := range []string{"STRIPE_SECRET_KEY=", "JWT_SECRET:", "- PLAIN", "image: shop"} {
		if !strings.Contains(out.Compose, kept) {
			t.Errorf("%q should stay:\n%s", kept, out.Compose)
		}
	}
	if spec.Env["DATABASE_URL"] == Hidden || strings.Contains(spec.Compose, Hidden) {
		t.Error("the original spec changed")
	}
	if got := redactCompose("services: [unclosed"); strings.Contains(got, "unclosed") {
		t.Errorf("an unparseable file should be hidden whole: %q", got)
	}
}
