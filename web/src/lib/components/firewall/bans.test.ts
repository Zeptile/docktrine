import { test } from "node:test";
import assert from "node:assert/strict";
import { describeBans, fromForm, short, toForm } from "./bans.ts";
import { ruleLabel } from "./util.ts";

const saved = { enabled: true, hits: 20, window: "10m0s", first: "10m0s", longest: "24h0m0s", allow: ["203.0.113.9/32", "2001:db8::5/128", "198.51.100.0/24"], own_hostnames: false };

test("durations are written short", () => {
  assert.deepEqual(["10m0s", "24h0m0s", "1h30m0s", "90s"].map(short), ["10m", "24h", "1h30m", "90s"]);
  assert.equal(describeBans(saved), "A visitor with 20 refused requests in 10m is banned for 10m, twice as long each time, up to 24h.");
});

test("the form keeps the settings", () => {
  const f = toForm(saved);
  assert.equal(f.allow, "203.0.113.9\n2001:db8::5\n198.51.100.0/24");
  assert.deepEqual(fromForm(f), { ...saved, window: "10m", first: "10m", longest: "24h", allow: ["203.0.113.9", "2001:db8::5", "198.51.100.0/24"] });
});

test("the form says what's wrong", () => {
  const f = toForm(saved);
  assert.match(fromForm({ ...f, hits: 1 }) as string, /at least 2/);
  assert.match(fromForm({ ...f, hits: null }) as string, /at least 2/);
  assert.match(fromForm({ ...f, longest: "a day" }) as string, /longest/);
  assert.match(fromForm({ ...f, window: " " }) as string, /like 10m/);
});

test("a ban's event isn't a firewall rule", () => assert.equal(ruleLabel({ rule_id: 403 }), "Ban"));
