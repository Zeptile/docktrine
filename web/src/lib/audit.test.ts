import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";
import type { AuditEvent } from "./api";
import { categories, detailText, hasWording, isSensitive } from "./audit.ts";

const event = (action: string, detail?: Record<string, unknown>, outcome: AuditEvent["outcome"] = "ok"): AuditEvent => ({
  id: 1, at: "", actor: "ana", via: "session", ip: "", action, target: "", outcome, status: 200, detail,
});

// Every action the API records, read from its source: act("…") on its
// routes, and what the handlers and the middleware name themselves
function actions(): string[] {
  const root = new URL("../../../cmd/api/", import.meta.url);
  const files = ["", "handlers/", "middleware/"].flatMap((dir) =>
    readdirSync(new URL(dir, root)).filter((f) => f.endsWith(".go") && !f.endsWith("_test.go")).map((f) => dir + f)
  );
  const found = new Set<string>();
  for (const f of files) {
    const text = readFileSync(new URL(f, root), "utf8");
    for (const m of text.matchAll(/\b(?:act\(|Audit\(c, |AuditAction\(c, |record\(|Action:\s*)"([a-z_.]+)"/g)) found.add(m[1]);
  }
  return [...found].sort();
}

test("every action the API records has wording and a filter", () => {
  const all = actions();
  // Found the routes, the handlers' own and the ones from elsewhere
  for (const a of ["network.rotate", "auth.login_failed", "auth.key_invalid", "shell.container_open", "server.join", "user.admin_invite"]) assert.ok(all.includes(a), `${a} not found in the source`);
  assert.ok(all.length > 70, `only ${all.length} actions found`);
  assert.deepEqual(all.filter((a) => !hasWording(a)), [], "no wording in audit.ts");
  assert.deepEqual(all.filter((a) => !categories.some((c) => a.startsWith(c.id))), [], "no category in audit.ts");
});

test("marks what matters for security", () => {
  for (const a of ["route.update", "lb.settings", "network.join", "grant.add", "role.update"]) assert.ok(isSensitive(event(a)), a);
  for (const a of ["env.deploy", "auth.login", "registry.gc"]) assert.ok(!isSensitive(event(a)), a);
  assert.ok(isSensitive(event("env.deploy", undefined, "denied")));
  // Nothing happened, unless it was refused
  assert.ok(!isSensitive(event("route.update", { dry_run: true })));
  assert.ok(isSensitive(event("route.update", { dry_run: true }, "denied")));
});

test("says what changed", () => {
  const route = (...a: string[]) => ({ id: 3, updated_at: String(a.length), name: "x", backends: a.map((address) => ({ address })) });
  assert.deepEqual(detailText(event("route.update", { before: route("a:1"), after: route("a:1", "b:1") })), ["backends: a:1 → a:1, b:1"]);
  assert.deepEqual(detailText(event("route.create", { after: route("a:1") })), ["to a:1"]);
  assert.deepEqual(detailText(event("route.update", { dry_run: true, before: route("a:1"), after: route("a:1") })), ["only checked, nothing changed"]);
  assert.deepEqual(detailText(event("lb.settings", { before: { router: "npm", options: { a: 1 } }, after: { router: "lb", options: {} } })), ["router: npm → lb", "options changed"]);
  assert.deepEqual(detailText(event("grant.add", { role: "viewer", scope: "*" })), ["viewer everywhere"]);
  assert.deepEqual(detailText(event("link.revoke", { consumer: "shop/*", before: "granted", after: "revoked" })), ["consumer: shop/*", "granted → revoked"]);
  assert.ok(isSensitive(event("link.approve")));
  assert.deepEqual(detailText(event("server.isolation", { before: "off", after: "on" })), ["off → on"]);
  assert.ok(isSensitive(event("server.isolation")));
  assert.deepEqual(detailText(event("server.host_ports", { before: "open", after: "closed" })), ["open → closed"]);
  assert.ok(isSensitive(event("server.host_ports")));
  assert.deepEqual(detailText(event("server.minimum", { before: "docker", after: "default" })), ["docker → default"]);
  assert.deepEqual(detailText(event("env.below_minimum", { node: "eu-1", minimum: "default", what: "runs web with NET_RAW" })), ["on eu-1, whose minimum is default: runs web with NET_RAW"]);
  assert.deepEqual(detailText(event("env.security_kept", { before: "default", after: "strict", result: "Fine." })), ["default → strict", "Fine."]);
  assert.ok(isSensitive(event("server.minimum")));
  assert.deepEqual(detailText(event("server.container_accept", { container: "agent", reaches: "is privileged", reason: "ours" })), ["agent, which is privileged", "reason: ours"]);
  const settings = { format: "slack", host: "https://a.example.com" };
  assert.deepEqual(detailText(event("alert.channel_update", { settings, enabled: false, secrets_changed: ["url"] })), ["slack to https://a.example.com", "turned off", "new url"]);
  assert.deepEqual(detailText(event("alert.channel_test", { result: "failed" })), ["failed"]);
  assert.deepEqual(detailText(event("alert.channel_add", { settings: { host: "smtp.example.com", to: "a@example.com" } })), ["email to a@example.com through smtp.example.com"]);
  assert.deepEqual(detailText(event("alert.heartbeat_set", { host: "https://m.example.com", every_minutes: 5, secrets_changed: ["url"] })), ["https://m.example.com every 5 min", "new url"]);
  assert.ok(isSensitive(event("alert.channel_update")));
  assert.deepEqual(detailText(event("auth.login_failed", { second_step: true })), ["with a code from the authenticator app"]);
  assert.deepEqual(detailText(event("auth.login", { second_step: true, recovery_code: true })), ["with a recovery code"]);
  assert.deepEqual(detailText(event("auth.login", { passkey: "Laptop" })), ["with the passkey Laptop"]);
  assert.deepEqual(detailText(event("account.passkey_remove", { passkey: "Laptop" })), ["Laptop"]);
  assert.deepEqual(detailText(event("auth.login", { enrolled: "passkey" })), ["set up a passkey"]);
  assert.deepEqual(detailText(event("user.settings", { second_factor_required: false })), ["a second factor is optional"]);
  assert.ok(isSensitive(event("user.settings")) && isSensitive(event("account.passkey_remove")));
  assert.ok(isSensitive(event("account.totp_off")) && isSensitive(event("user.reset_factors")));
});
