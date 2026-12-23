import { test } from "node:test";
import assert from "node:assert/strict";
import { expiryLabel, lifetimeLabel, parseAddresses } from "./keys.ts";

test("when a key expires", () => {
  const now = Date.parse("2026-01-01T00:00:00Z");
  const at = (iso: string | null) => expiryLabel({ expires_at: iso }, now);
  assert.equal(at(null), "doesn't expire");
  assert.equal(at("2026-01-01T05:00:00Z"), "expires in less than a day");
  assert.equal(at("2026-01-02T05:00:00Z"), "expires in 1 day");
  assert.equal(at("2026-04-01T00:00:00Z"), "expires in 90 days");
  assert.equal(at("2026-03-31T23:59:58Z"), "expires in 90 days");
  assert.match(at("2025-12-31T23:59:00Z"), /^expired on /);
  assert.equal(lifetimeLabel(0), "Doesn't expire");
  assert.equal(lifetimeLabel(45), "45 days");
});

test("addresses as people type them", () => {
  assert.deepEqual(parseAddresses(" 203.0.113.0/24,2001:db8::1\n192.0.2.1 , "), ["203.0.113.0/24", "2001:db8::1", "192.0.2.1"]);
  assert.deepEqual(parseAddresses("  "), []);
});
