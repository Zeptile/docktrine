// npm test (Node's own runner; it strips the types)
import { test } from "node:test";
import assert from "node:assert/strict";
import type { BackendState, LBRoute, RouteState } from "$lib/api";
import { backupProblem, health, inNetwork, policy, to } from "./util.ts";

const route = (o: Partial<LBRoute> = {}): LBRoute => ({
  id: 1, name: "r", kind: "http", hostnames: ["a.example.com"], match: {}, tls: "auto", options: {}, priority: 0, source: "custom", enabled: true, created_at: "", updated_at: "",
  backends: [{ address: "a:80" }, { address: "b:80" }, { address: "c:80", backup: true }], ...o,
});

test("says which choices don't go with backups", () => {
  const ok = (o: Partial<LBRoute>) => assert.equal(backupProblem(route(o)), "");
  const no = (o: Partial<LBRoute>, why: RegExp) => assert.match(backupProblem(route(o)), why);
  ok({});
  ok({ options: { balance: "random_two", sticky: "off" } });
  ok({ kind: "tcp", options: { balance: "least_conn" } });
  // Nothing to say without backups
  ok({ kind: "udp", backends: [{ address: "a:1", weight: 3 }], options: { balance: "first", sticky: "client_ip" } });
  no({ kind: "udp" }, /UDP/);
  no({ backends: [{ address: "a:80", backup: true }] }, /at least one/);
  no({ backends: [{ address: "a:80" }, { address: "a:80", backup: true }] }, /^a:80 is both/);
  no({ options: { balance: "first" } }, /already fails over/);
  no({ kind: "tcp", options: { balance: "random_two" } }, /On a TCP route/);
  no({ options: { sticky: "cookie" } }, /sticky/);
  no({ backends: [{ address: "a:80", weight: 2 }, { address: "b:80", backup: true }] }, /weights/);
});

test("backups show in the list and the policy", () => {
  assert.equal(to(route()), "a:80, b:80, c:80 (backup)");
  assert.equal(policy(route()), "passive checks · round robin · 1 backup");
  assert.equal(policy(route({ backends: [{ address: "a:80" }] })), "");
});

test("a route's health counts its main backends", () => {
  const say = (states: BackendState["state"][], on: boolean | null = false) => {
    const backends = states.map((state, i) => ({ address: `${i}`, state, takes_traffic: true, backup: i > 1, in_flight: 0, requests: 0, errors_5xx: 0 }));
    const h = health(route(), { id: 1, name: "r", kind: "http", backends, on_backups: on } as unknown as RouteState, null);
    return `${h.level}: ${h.text}`;
  };
  assert.equal(say(["healthy", "healthy", "healthy"]), "ok: 2/2 healthy");
  assert.equal(say(["healthy", "unhealthy", "healthy"]), "warn: 1/2 healthy");
  assert.equal(say(["unhealthy", "unhealthy", "healthy"], true), "warn: on its backups");
  assert.equal(say(["unhealthy", "unhealthy", "unhealthy"]), "bad: 0/2 healthy");
  assert.equal(say(["healthy", "healthy", "unhealthy"]), "warn: 2/2 healthy, backup down");
  assert.equal(say(["healthy", "healthy", "unhealthy", "healthy"]), "warn: 2/2 healthy, 1/2 backups down");
  // Without health checks
  assert.equal(say(["not_checked", "not_checked", "not_checked"], null), "none: not checked");
  assert.equal(say(["not_checked", "not_checked", "unhealthy"]), "warn: backup down");
  assert.equal(say(["unhealthy", "not_checked", "not_checked"]), "warn: 1/2 failing");
});

test("backends on the private network", () => {
  const on = (...a: string[]) => inNetwork(a.map((address) => ({ address })), "10.88.0.0/16");
  assert.equal(on("192.168.1.20:80", "10.88.3.16:80"), "10.88.3.16:80");
  assert.equal(on("10.89.0.1:80", "nas.example.com:80", "10.88:80", ""), "");
  assert.equal(inNetwork([{ address: "10.88.0.16:80" }], ""), "");
  assert.equal(inNetwork([{ address: "10.88.0.130:80" }], "10.88.0.128/25"), "10.88.0.130:80");
  assert.equal(inNetwork([{ address: "10.88.0.127:80" }], "10.88.0.128/25"), "");
});
