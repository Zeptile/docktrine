import { test } from "node:test";
import assert from "node:assert/strict";
import type { AlertRow, CheckReport, ContainerReport, QuarantineView, RunningContainer, SecurityTrial, SecurityView, Server } from "./api";
import { alertItem, attention, envState, leavesSandbox, limits, machineLevel, machineState, minimumState, nodeLine, ofService, planLines, portsState, readsOf, redeploySpec, sameProfile, tidy, tryAgain, withAdvice, yaml, type EnvSecurity, type Machine } from "./security.ts";

const check = (id: string, status: "ok" | "warning" | "failed" | "unknown", title = id) => ({ id, status, title });
const report = (checks: CheckReport["checks"], error?: string): CheckReport => ({ node: "a", gateway: false, at: "", versions_date: "", checks, error });
const runs = (containers: RunningContainer[], error?: string): ContainerReport => ({ node: "a", at: "", running: 3, containers, error });
const container = (c: Partial<RunningContainer>): RunningContainer => ({ status: "looser", name: "x-1", id: "1", image: "x", more: [], reaches: [], ...c });
const env = (e: Partial<EnvSecurity> = {}): EnvSecurity => ({ app: "shop", env: "prod", nodes: ["a"], ...e });
const alert = (a: Partial<AlertRow>): AlertRow => ({ id: 1, kind: "container-looser", subject: "a shop/prod", severity: "warning", message: "m", first_seen: "", last_seen: "", ...a });
const trial = (t: Partial<SecurityTrial>): SecurityTrial => ({ id: 1, state: "put_back", security: { profile: "strict" }, previous: { profile: "default" }, minutes: 3, from_deployment_id: 1, deployment_id: 2, reasons: [], created_by: "sam", created_at: "", ...t });

test("what isn't known is never fine", () => {
  assert.equal(machineState({ name: "a" }).level, "off");
  assert.equal(machineState({ name: "a", checks: report([]) }).level, "off");
  assert.equal(machineState({ name: "a", checks: report([check("x", "ok")], "timed out") }).level, "off");
  assert.equal(machineState({ name: "a", checks: report([check("x", "ok"), check("y", "unknown")]) }).level, "off");
  assert.equal(portsState({ name: "a", checks: report([check("host-ports", "ok")], "timed out") }).text, "Not known");
  // The checks are fine, but what runs there couldn't be read
  const m: Machine = { name: "a", checks: report([check("x", "ok")]) };
  assert.equal(machineLevel(m), "off");
  assert.equal(machineLevel({ ...m, containers: runs([], "timed out") }), "off");
  assert.equal(machineLevel({ ...m, containers: runs([]) }), "ok");
  assert.equal(minimumState({ node: "a", minimum: "default", below: [], unknown: true }).level, "off");
  assert.equal(minimumState({ node: "a", minimum: "docker", below: [] }).level, "off");
  assert.equal(nodeLine({ name: "a", host: "", ports_closed: true, minimum_profile: "default" } as Server, []).level, "off");
});

test("a way to the node makes a container serious", () => {
  const way = container({ more: ["is privileged"], reaches: ["is privileged"] });
  assert.equal(machineLevel({ name: "a", checks: report([check("x", "ok")]), containers: runs([way]) }), "bad");
  assert.equal(machineLevel({ name: "a", checks: report([check("x", "ok")]), containers: runs([container({ more: ["has no limit on processes"] })]) }), "warn");
});

test("a service has its stack's profile, and not its other settings", () => {
  const s = { profile: "strict" as const, user: "1", sandbox: "gvisor" as const, services: { db: { profile: "" as const, user: "70" } } };
  assert.deepEqual(ofService(s, "db"), { profile: "strict", user: "70", sandbox: "gvisor" });
  assert.deepEqual(ofService(s, "web"), { profile: "strict", user: "1", sandbox: "gvisor" });
  assert.equal(leavesSandbox(s, { profile: "strict" }), true);
  assert.equal(leavesSandbox(s, s), false);
});

test("yaml writes a user of digits as text", () => {
  assert.equal(yaml({ profile: "strict" }, "prod"), "environments:\n  prod:\n    security: strict");
  assert.equal(yaml({ profile: "strict", user: "101", writable: ["/run"], services: { db: { profile: "docker" } } }, "prod"),
    'environments:\n  prod:\n    security:\n      profile: strict\n      user: "101"\n      writable: [/run]\n      services:\n        db: docker');
});

test("tidy leaves out what the profile doesn't take", () => {
  assert.deepEqual(tidy({ profile: "default", writable: ["/run"], cap_add: ["CHOWN"], user: "" }), { profile: "default", cap_add: ["CHOWN"] });
  assert.deepEqual(tidy({ profile: "docker", cap_add: ["CHOWN"], pids: 5 }), { profile: "docker", pids: 5 });
  assert.deepEqual(tidy({ profile: "strict", services: { db: { profile: "", writable: ["/run"] }, web: { profile: "" } } }), { profile: "strict", services: { db: { profile: "", writable: ["/run"] } } });
});

test("trying again takes the advice, unless it's a looser profile", () => {
  assert.deepEqual(tryAgain(trial({ reasons: [{ text: "", add: "writable: [/run, /var/cache]" }] })), { profile: "strict", writable: ["/run", "/var/cache"] });
  assert.equal(tryAgain(trial({ reasons: [{ text: "", add: "profile: docker" }] })), undefined);
  assert.equal(tryAgain(trial({ reasons: [{ text: "it stopped" }] })), undefined);
  assert.deepEqual(withAdvice({ profile: "strict" }, 'user: "70"', "db").services, { db: { profile: "", sandbox: undefined, user: "70" } });
});

test("deploying again sends what a deploy gets, not what ran", () => {
  const spec = { app: "a", environment: "b", node: "c", security: { profile: "strict" as const } };
  assert.equal(redeploySpec(spec, { security: { profile: "default" } }).security?.profile, "default");
  assert.equal(redeploySpec(spec, {}).security?.profile, "strict");
  assert(sameProfile({ profile: "default" }, { profile: "default", user: undefined }));
});

test("a plan that can't start doesn't say it can", () => {
  const plan = { from: { profile: "default" as const }, to: { profile: "strict" as const }, minutes: 3, volumes: [], notes: [], blocked: ["the image runs as root"] };
  assert.equal(planLines(plan, false).some((l) => l.id === "starts"), false);
  assert.equal(planLines({ ...plan, blocked: [] }, false)[0].title, "It can start with strict");
});

test("what it could read is changed only when that's known", () => {
  const q = { app: "wiki", environment: "prod", quarantined: true, complete: true, quarantine: { state: "on", by: "sam", at: "2026-12-26T10:00:00Z", routes_done: true, nodes: [] }, reads: { secrets_of: "prod", secrets: ["OLD", "NEW", "GONE"], databases: [], links: [], node: [], node_known: true } } as QuarantineView;
  const secrets = [{ key: "OLD", updated_at: "2026-12-26T09:00:00Z" }, { key: "NEW", updated_at: "2026-12-26T11:00:00Z" }];
  assert.deepEqual(readsOf(q, secrets).map((r) => r.changed), [false, true, undefined]);
  assert.deepEqual(readsOf(q, undefined).map((r) => r.changed), [undefined, undefined, undefined]);
});

test("the same warning on two nodes is one thing to do, two warnings of one check aren't", () => {
  const m = (name: string, title: string): Machine => ({ name, checks: report([check("minimum", "warning", title)]), containers: runs([]) });
  assert.equal(attention([m("a", "none"), m("b", "none")], []).later.length, 1);
  assert.equal(attention([m("a", "none"), m("b", "below")], []).later.length, 2);
  const lost = attention([{ name: "a", checksError: "timed out", containersError: "timed out" }], []);
  assert.deepEqual([lost.now.length, lost.later.length, lost.unknown.length], [0, 0, 1]);
});

test("a quarantine that's being lifted needs nobody", () => {
  assert.equal(attention([], [env({ inQuarantine: "on" })]).now.length, 1);
  assert.equal(attention([], [env({ inQuarantine: "deploying" })]).now.length, 0);
});

test("a node that was looked at knows better than its alert", () => {
  assert.equal(envState(env(), [alert({ severity: "critical" })])?.level, "bad");
  assert.equal(envState(env(), [alert({})], [{ name: "a", containers: runs([]) }]), undefined);
  assert.equal(envState(env(), [alert({ subject: "a my-shop/prod" })]), undefined);
  assert.equal(envState(env({ view: { trial: trial({ state: "failed" }) } as SecurityView }), [])?.level, "bad");
});

test("alerts lead to the node, or to the app for who can't look at it", () => {
  assert.equal(alertItem(alert({}), () => true)?.action?.href, "#/security/nodes/a");
  assert.equal(alertItem(alert({}), () => false)?.action?.href, "#/apps/shop/prod/security");
  assert.equal(alertItem(alert({ kind: "node-security", subject: "the gateway runc" }), () => true)?.action?.href, "#/security/gateway");
  assert.equal(alertItem(alert({ kind: "database-backup", subject: "x" }), () => true), undefined);
});

test("limits says what strict leaves", () => {
  assert.equal(limits({ profile: "strict", cap_add: ["CHOWN"] })[0], "No new privileges, no capabilities but CHOWN");
});
