// npm test (Node's own runner; it strips the types)
import { test } from "node:test";
import assert from "node:assert/strict";
import type { LBRoute, WAFEventCount } from "$lib/api";
import { apiFilter, bytes, describe, effective, evidence, exclusionPath, followsDefault, groupExclusions, matches, localPatchEvents, localPatchState, pageLink, parseBytes, readQuery, ruleLabel, settable, writeQuery } from "./util.ts";

const route = (o: Partial<LBRoute> = {}): LBRoute => ({
  id: 1, name: "r", kind: "http", hostnames: ["a.example.com"], match: {}, tls: "auto", options: {}, priority: 0, source: "custom", enabled: true, created_at: "", updated_at: "",
  backends: [{ address: "a:80" }], ...o,
});

test("merges a route's firewall over the default, as the server does", () => {
  const def = { mode: "detect" as const, body_limit: 16384 };
  assert.equal(effective(route(), def).mode, "detect");
  assert.equal(effective(route(), def).body_limit, 16384);
  assert.equal(effective(route(), def).paranoia, 1);
  assert.equal(effective(route({ firewall: { mode: "block", paranoia: 3 } }), def).mode, "block");
  assert.equal(effective(route({ firewall: { paranoia: 3 } }), def).mode, "detect");
  assert.equal(effective(route({ firewall: { paranoia: 3 } }), def).paranoia, 3);
  // Docktrine's own routes are off unless they say otherwise
  assert.equal(effective(route({ source: "system" }), def).mode, "off");
  assert.equal(effective(route({ source: "system", firewall: { mode: "detect" } }), def).mode, "detect");
  // Nothing to inspect on TCP or a redirect
  assert.equal(effective(route({ kind: "tcp" }), def).mode, "off");
  assert.equal(effective(route({ options: { redirect: { to: "https://x" } } }), def).mode, "off");
  assert.deepEqual(effective(route({ firewall: { over_limit: { others: "pass" } } }), {}).over_limit, { uploads: "pass", others: "pass" });
});

test("knows which routes follow the default and which can be set", () => {
  assert.ok(followsDefault(route()));
  assert.ok(followsDefault(route({ firewall: {} })));
  assert.ok(!followsDefault(route({ firewall: { mode: "off" } })));
  assert.ok(settable(route({ source: "system" })));
  assert.ok(!settable(route({ source: "generated" })));
  assert.ok(!settable(route({ kind: "udp" })));
});

test("evidence: unknown isn't zero, and limits and bans have none", () => {
  const values = (status: number | null, client_ok: number | null, credentials: boolean | null, rule_id = 942100) =>
    evidence({ rule_id, status, client_ok, credentials }).map((x) => x.value);
  assert.deepEqual(values(200, 12, true), ["200", "12 in an hour", "Yes"]);
  assert.deepEqual(values(0, 0, false), ["None: refused by the firewall", "None in an hour", "No"]);
  assert.deepEqual(values(404, 1000, false), ["404", "1,000 or more in an hour", "No"]);
  assert.deepEqual(values(null, null, null), ["Not known", "Not known", "Not known"]);
  assert.deepEqual(values(200, 0, true, 0).length, 3);
  assert.deepEqual(values(null, null, null, 429), []);
  assert.deepEqual(values(null, null, null, 403), []);
});

test("sizes", () => {
  assert.equal(bytes(16384), "16 KiB");
  assert.equal(bytes(1 << 20), "1 MiB");
  assert.equal(bytes(1536), "1.5 KiB");
  assert.equal(bytes(100), "100 B");
  assert.equal(parseBytes("16 KiB"), 16384);
  assert.equal(parseBytes("16k"), 16384);
  assert.equal(parseBytes("2048"), 2048);
  assert.equal(parseBytes("1 MB"), 1 << 20);
  assert.ok(Number.isNaN(parseBytes("lots")));
  assert.equal(describe({ mode: "off" }), "off");
  assert.equal(describe({ mode: "block", paranoia: 2, body_limit: 8192, exclusions: [{ rule: 1 }] }), "block, paranoia 2, 8 KiB of a body inspected, 1 rule excluded");
  assert.equal(describe({ mode: "detect", patches_off: ["VP-0001"] }), "detect, paranoia 1, 128 KiB of a body inspected, 1 virtual patch off");
});

test("maps the events' API links to pages", () => {
  assert.equal(pageLink("/api/routes/7"), "#/routes/7");
  assert.equal(
    pageLink("/api/apps/shop/prod/logs?since=2026-12-18T10%3A00%3A00Z&tail=1000&until=2026-12-18T10%3A02%3A00Z"),
    "#/apps/shop/prod/logs?since=2026-12-18T10%3A00%3A00Z&until=2026-12-18T10%3A02%3A00Z",
  );
  assert.equal(pageLink(undefined), undefined);
});

test("keeps the filters in the address", () => {
  const f = readQuery("route=3&action=blocked&by=rule&window=7d");
  assert.deepEqual(f, { route: 3, rule: undefined, client: undefined, action: "blocked", window: "7d", by: "rule" });
  assert.equal(writeQuery(f), "route=3&action=blocked&window=7d&by=rule");
  // The last day is the default, and isn't written
  assert.equal(writeQuery(readQuery("")), "");
  assert.equal(apiFilter({ window: "1h" }, new Date("2026-12-18T10:00:00Z")).since, "2026-12-18T09:00:00Z");
  assert.equal(apiFilter({ window: "" }).since, undefined);
});

test("an exclusion from an event starts at its path, without the query", () => {
  assert.equal(exclusionPath("/search?q=1' or 1=1"), "/search");
  assert.equal(exclusionPath("/a/b#x"), "/a/b");
  assert.equal(exclusionPath("*"), "/");
});

test("says whether a local patch is off, logging or active", () => {
  assert.equal(localPatchState({ enabled: true, detect: true }), "logging");
  assert.equal(localPatchState({ enabled: true, detect: false }), "active");
  assert.equal(localPatchState({ enabled: false, detect: true }), "off");
});

test("finds a local patch's events by its rule range", () => {
  const g = (key: string): WAFEventCount => ({ key, events: 1, blocked: 0, requests: 1, first: "", last: "" });
  const all = ["942100", "4000099", "4000100", "4000101", "4000199", "4000200", "4001000"].map(g);
  assert.deepEqual(localPatchEvents("LP-0001", all).map((x) => x.key), ["4000100", "4000101", "4000199"]);
  assert.deepEqual(localPatchEvents("LP-0010", all).map((x) => x.key), ["4001000"]);
  assert.deepEqual(localPatchEvents("LP-0003", all), []);
});

test("names what isn't a firewall rule", () => {
  assert.equal(ruleLabel({ rule_id: 429 }), "Rate limit");
  assert.equal(ruleLabel({ rule_id: 0, over_limit: "refuse" }), "Body over the limit (refused)");
  assert.equal(ruleLabel({ rule_id: 942100 }), "942100");
});

test("exclusions group by rule or by path", () => {
  const list = [{ rule: 911100, path: "/b" }, { rule: 930120, path: "/a" }, { rule: 911100, path: "/a" }, { rule: 942100 }];
  assert.deepEqual(groupExclusions(list, "rule").map((g) => [g.key, g.items.map((x) => x.path)]), [["911100", ["/a", "/b"]], ["930120", ["/a"]], ["942100", [undefined]]]);
  assert.deepEqual(groupExclusions(list, "path").map((g) => [g.key, g.items.map((x) => x.rule)]), [["", [942100]], ["/a", [911100, 930120]], ["/b", [911100]]]);
});

test("a search matches every word, anywhere", () => {
  assert.ok(matches("", "x"));
  assert.ok(matches("log4 2021", "Log4Shell", "CVE-2021-44228"));
  assert.ok(!matches("log4 2022", "Log4Shell", "CVE-2021-44228"));
});
