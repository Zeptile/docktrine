import { test } from "node:test";
import assert from "node:assert/strict";
import type { DatabaseDetails, DatabaseOperation, DatabaseSnapshot, DatabaseStatus, SnapshotSummary, SnapshotTarget } from "./api.ts";
import { byUrgency, linkState, localTime, nameProblem, names, progress, snapshotWhy, summary, usable, utcTime, version, what } from "./databases.ts";

const op = (o: Partial<DatabaseOperation> = {}): DatabaseOperation => ({
  id: 7, kind: "create", phase: "", params: {}, status: "succeeded", log: "", created_by: "sam",
  created_at: "2026-12-24T10:00:00Z", finished_at: "2026-12-24T10:00:20Z", ...o,
});
const running = (o: Partial<DatabaseOperation>) => op({ status: "running", finished_at: undefined, ...o });
const healthy: DatabaseStatus = {
  number: 1, node: "tor-1", container: "running", healthy: true,
  health: { version: "18.7", primary: true, started_at: "", size_bytes: 1, connections: 0, max_connections: 100, apps: {} },
};
const place = (t: Partial<SnapshotTarget> = {}): SnapshotTarget => ({
  kind: "node", keep_days: 7, daily_at: "03:00", state: "ok", used_bytes: 1, gaps: [], next_at: "", waiting_bytes: 0, disk_free_bytes: 1, disk_bytes: 2, ...t,
});
const snap = (s: Partial<DatabaseSnapshot> = {}): DatabaseSnapshot => ({
  id: 3, target: "node", reason: "scheduled", created_by: "", status: "ok", size_bytes: 1, data_bytes: 1, started_at: "2026-12-24T03:00:00Z", ...s,
});
const db = (d: Partial<DatabaseDetails> = {}): DatabaseDetails => ({
  id: 1, name: "shop-db", engine: "postgresql", version: "18", image: "postgres:18.6-trixie@sha256:abc", memory_mb: 1024, cpus: 0, state: "running",
  created_by: "sam", created_at: "", instances: [{ number: 1, server: "tor-1", role: "primary", volume: "v" }],
  status: [healthy], operations: [op()], links: [{ database: "shop-db", app: "shop", environment: "prod", dbname: "shop", secret: "DATABASE_URL", state: "linked", at: "" }],
  snapshots: { targets: [place()], last: snap(), overdue: false }, ...d,
});

test("nothing is wrong with one that answers", () => {
  const s = summary(db());
  assert.deepEqual([s.level, s.text, s.problems.length, s.running], ["ok", "running", 0, undefined]);
  // Before its node was asked it is what was last known
  assert.equal(summary({ ...db(), status: undefined }).level, "ok");
});

test("one that doesn't answer never shows as running", () => {
  const cases: [Partial<DatabaseStatus>, string, string[]][] = [
    [{ container: "unknown", error: "no route to host" }, "tor-1 doesn't answer", []],
    [{ container: "missing" }, "container gone", ["start"]],
    [{ container: "exited" }, "not running", ["start", "logs"]],
    [{ container: "restarting" }, "keeps restarting", ["start", "logs"]],
    [{ container: "running", error: "starting up" }, "doesn't answer", ["logs"]],
  ];
  for (const [status, text, actions] of cases) {
    const s = summary(db({ status: [{ number: 1, node: "tor-1", container: "", healthy: false, ...status }] }));
    assert.equal(s.level, "bad", text);
    assert.equal(s.text, text);
    assert.equal(s.problems[0].kind, "error");
    assert.deepEqual(s.problems[0].actions.map((a) => a.to), actions);
  }
});

test("stopped, destroyed and failed say what one can do", () => {
  const stopped = summary(db({ state: "stopped", status: [{ ...healthy, container: "exited", healthy: false }] }));
  assert.equal(stopped.level, "off");
  assert.match(stopped.problems[0].text, /shop\/prod can't use it/);
  const gone = summary(db({ state: "destroyed" }));
  assert.deepEqual(gone.problems[0].actions.map((a) => a.to), ["start", "settings/destroy"]);
  const failed = summary(db({ state: "failed", message: "can't reach tor-1", links: [], operations: [op({ status: "failed", message: "can't reach tor-1" })] }));
  assert.equal(failed.problems.length, 1);
  assert.match(failed.problems[0].text, /^Can't reach tor-1\. Everything made so far was removed\.$/);
  assert.deepEqual([db(), db({ state: "stopped" }), db({ state: "creating" }), db({ state: "failed" }), db({ state: "destroyed" })].map(usable), [true, true, false, false, false]);
});

test("a change that failed stays until the next one", () => {
  const link = op({ id: 9, kind: "link", status: "failed", message: "no such thing", params: { app: "blog", environment: "prod" } });
  const s = summary(db({ operations: [link, op()] }));
  assert.equal(s.level, "warn");
  assert.equal(s.problems[0].title, "Linking blog/prod failed.");
  assert.equal(s.problems[0].actions[0].to, "overview/op-9");
  assert.equal(summary(db({ operations: [op({ kind: "stop" }), link] })).problems.length, 0);
});

test("progress joins the phases that are one step to someone", () => {
  const phases = ["image", "network", "volumes", "publish", "container", "ready", "access", "open"];
  const link = running({ kind: "link", phases, phase: "access", params: { app: "blog", environment: "prod" }, log: "10:00:01 Getting postgres:18.7-trixie@sha256:0123abc\n" });
  const p = progress("shop-db", link);
  assert.equal(p.title, "Linking blog/prod");
  assert.deepEqual(p.phases, ["Check the server", "Make its database and user", "Let it through the firewall"]);
  assert.equal(p.at, 1);
  assert.equal(p.note, "Getting postgres:18.7-trixie");
  assert.equal(progress("shop-db", running({ phases: ["image", "init"], phase: "" })).at, 0);
  // One this page doesn't know yet
  assert.deepEqual(progress("shop-db", running({ phases: ["image", "newer"], phase: "newer" })).phases, ["Get PostgreSQL", "newer"]);
  const undoing = summary(db({ state: "creating", operations: [running({ status: "undoing", message: "no room" })] }));
  assert.equal(undoing.text, "cleaning up");
  assert.equal(undoing.running?.note, "No room.");
});

test("operations read as what was done", () => {
  assert.equal(what(op({ kind: "destroy" })), "Destroyed, data kept");
  assert.equal(what(op({ kind: "destroy", params: { delete_data: true } })), "Destroyed with its data");
  assert.equal(what(op({ kind: "unlink" })), "Closed links of removed apps");
  assert.equal(what(running({ kind: "rotate", params: { app: "a", environment: "b" } })), "Changing the password of a/b");
  assert.equal(progress("shop-db", running({ kind: "destroy" })).title, "Destroying shop-db, data kept");
});

test("a refused link isn't one with data", () => {
  const l = { database: "d", app: "a", environment: "b", secret: "S", at: "", state: "unlinked" as const, revoked: true };
  assert.equal(linkState(l).text, "refused");
  assert.equal(linkState({ ...l, dbname: "a" }).text, "unlinked");
});

test("names are checked as the API does", () => {
  for (const n of ["shop", "shop-db", "a", "db2", "a".repeat(40)]) assert.equal(nameProblem(n), "", n);
  for (const n of ["Shop", "shop_db", "-shop", "shop-", "shop-ro", "options", "new", "a/b", "a".repeat(41)]) assert.notEqual(nameProblem(n), "", n);
});

test("the list has what's wrong first", () => {
  const rows = [db({ name: "b" }), db({ name: "a" }), db({ name: "z", status: [{ ...healthy, container: "missing", healthy: false }] }), db({ name: "0", state: "stopped" })];
  assert.deepEqual(rows.map((d) => ({ d, s: summary(d) })).sort(byUrgency).map((r) => r.d.name), ["z", "a", "b", "0"]);
  assert.equal(names(["a", "b", "c"]), "a, b and c");
  assert.equal(version(db({ status: [] })), "18.6");
});

test("what's wrong with snapshots is said, worst first", () => {
  const cases: [Partial<SnapshotSummary>, string, string[]][] = [
    [{ targets: [place({ state: "setup" })], last: undefined }, "running", []],
    [{ targets: [place({ state: "paused", message: "the disk of tor-1 has only 1 GB free" })], failed: snap({ status: "failed" }) }, "snapshots paused", ["error"]],
    [{ targets: [place({ state: "filling", message: "x" })] }, "filling the disk", ["error"]],
    [{ targets: [place({ state: "behind", message: "x" })], failed: snap({ status: "failed" }) }, "archiving is behind", ["warning", "warning"]],
    [{ targets: [place({ state: "failing", message: "x" })], last: undefined }, "no snapshots", ["warning"]],
    [{ failed: snap({ id: 4, status: "failed", message: "no room" }) }, "snapshot failed", ["warning"]],
    [{ overdue: true }, "snapshot overdue", ["warning"]],
    [{ last: snap({ message: "damaged pages were found" }) }, "damaged data", ["error"]],
  ];
  for (const [part, text, kinds] of cases) {
    const s = summary(db({ snapshots: { targets: [place()], last: snap(), overdue: false, ...part } }));
    assert.deepEqual([s.text, s.problems.map((p) => p.kind)], [text, kinds]);
    assert.equal(s.level, kinds.length ? "warn" : "ok");
  }
  // A stopped one takes none, which is fine
  assert.equal(summary(db({ state: "stopped", snapshots: { targets: [place()], overdue: false, failed: snap({ status: "failed" }) } })).problems.length, 1);
  assert.deepEqual([snapshotWhy(snap()), snapshotWhy(snap({ reason: "manual", created_by: "sam" })), snapshotWhy(snap({ note: "before it" }))], ["daily", "by sam", "before it"]);
});

test("the daily time goes to UTC and back", () => {
  for (const t of ["00:00", "03:00", "12:30", "23:45"]) assert.equal(localTime(utcTime(t)), t);
});
