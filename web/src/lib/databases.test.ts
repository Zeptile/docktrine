import { test } from "node:test";
import assert from "node:assert/strict";
import type { DatabaseDetails, DatabaseInstance, DatabaseOperation, DatabaseSnapshot, DatabaseStatus, SnapshotSummary, SnapshotTarget } from "./api.ts";
import { axis, behind, byUrgency, copied, copyName, fenceState, fullIn, innerProblem, lag, linkState, localTime, mayWords, nameProblem, names, progress, promotable, replicaState, restorable, restoreFrom, sentence, settingChanges, SIZES, snapshotWhy, summary, TIMES, usable, utcTime, version, what } from "./databases.ts";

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
  snapshots: { targets: [place()], last: snap(), overdue: false },
  monitoring: { alerts: { disk_days: 14, lag_minutes: 5, connections_percent: 80 }, disk_soon: false, connections_high: false }, ...d,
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

test("only the settings that differ are sent", () => {
  const now = [{ name: "work_mem", value: "16MB" }, { name: "log_line_prefix", value: "" }, { name: "jit", value: "off" }];
  const rows = [...now];
  assert.deepEqual(settingChanges(now, rows), {});
  assert.deepEqual(settingChanges(now, [...rows, { name: "", value: "" }, { name: "statement_timeout", value: "" }]), {});
  assert.deepEqual(settingChanges(now, [{ name: "work_mem", value: "32MB " }, rows[1], { name: " Max_Connections", value: "200" }]), { work_mem: "32MB", jit: null, max_connections: "200" });
  // Emptied is taken out
  assert.deepEqual(settingChanges(now, [{ name: "work_mem", value: "" }, rows[1], rows[2]]), { work_mem: null });
});

test("changed settings, and going back to the old ones", () => {
  const phases = ["try", "apply", "ready"];
  const o = running({ kind: "configure", phase: "apply", phases, params: { changed: ["max_connections", "work_mem"] } });
  assert.equal(progress("shop-db", o).title, "Changing max_connections and work_mem");
  const many = ["a", "b", "c", "d", "e"];
  assert.equal(what(op({ kind: "configure", params: { changed: many } })), "Changed a, b, c and 2 more settings");
  assert.equal(what(op({ kind: "configure", params: { changed: many.slice(0, 4) } })), "Changed a, b, c and d");
  assert.deepEqual([progress("shop-db", o).phases.length, progress("shop-db", o).at], [3, 1]);
  assert.equal(what(op({ kind: "configure", params: { config: { memory_mb: 2048, cpus: 0 } } })), "Memory and CPUs changed");
  const back = summary(db({ operations: [{ ...o, status: "undoing", message: "it didn't start" }] }));
  assert.equal(back.text, "going back");
  assert.equal(back.running?.title, "Putting back the settings that shop-db had");
  assert.equal(what(op({ kind: "restart" })), "Restarted");
});

test("names in a server", () => {
  for (const good of ["shop", "shop_2", "0-day", "_x"]) assert.equal(innerProblem(good), "", good);
  for (const bad of ["Shop", "-x", "postgres", "pg_x", "docktrine_x", "shop_a", "a b", "x".repeat(61)]) assert.notEqual(innerProblem(bad), "", bad);
});

test("what a user may", () => {
  const u = { name: "maria", kind: "person", database: "shop", rights: "write", connections: 0, limit: 0 } as const;
  assert.deepEqual([mayWords(u), mayWords({ ...u, rights: "read" }), mayWords({ ...u, kind: "app" })], ["read and write shop", "read shop", "own shop"]);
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
    [{ targets: [place(), place({ kind: "s3", state: "paused", message: "s3.example.com doesn't answer" })] }, "S3 paused", ["error"]],
    [{ targets: [place(), place({ kind: "s3", state: "behind", message: "x" })], failed: snap({ target: "s3", status: "failed", message: "y" }) }, "S3 behind", ["warning", "warning"]],
    [{ targets: [place(), place({ kind: "s3", state: "failing", message: "x" })] }, "S3 doesn't work", ["warning"]],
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

test("which place has a moment, or why none does", () => {
  const at = (s: string) => new Date(s).getTime();
  const now = at("2026-12-24T10:00:00Z");
  const node = place({ from: "2026-12-20T03:00:00Z", to: "2026-12-24T09:59:00Z", gaps: [{ from: "2026-12-21T10:00:00Z", to: "2026-12-21T12:00:00.5Z" }] });
  const s3 = place({ kind: "s3", from: "2026-12-10T03:00:00Z", to: "2026-12-21T09:00:00Z" });
  for (const [when, from, why] of [
    ["2026-12-23T10:00:00Z", "node", /^$/], ["2026-12-11T10:00:00Z", "s3", /^$/], ["2026-12-20T10:00:00Z", "node", /^$/],
    ["2026-12-01T10:00:00Z", undefined, /Too long ago/], ["2026-12-21T11:00:00Z", undefined, /nearest that work are .*:00:00.* and .*:00:01/],
    ["2026-12-24T09:59:30Z", undefined, /newest that works/], ["2026-12-25T10:00:00Z", undefined, /hasn't come/], ["", undefined, /Choose/],
  ] as const) {
    const r = restoreFrom([node, s3], at(when), now);
    assert.equal(r.from?.kind, from, when);
    assert.match(r.why, why);
  }
  assert.match(restoreFrom([place()], at("2026-12-23T10:00:00Z"), now).why, /no snapshot/);
});

test("a restore in place is asked about until it's confirmed", () => {
  const one = { number: 1, server: "tor-1", role: "retired", volume: "v" };
  const two = { number: 2, server: "tor-1", role: "primary", volume: "w", restored_to: "2026-12-24T09:29:00Z" };
  const on = { ...healthy, number: 2 };
  const restored = summary(db({ instances: [one, two], status: [on] }));
  assert.deepEqual([restored.level, restored.text], ["warn", "restore to confirm"]);
  assert.match(restored.problems[0].title, /^Restored to .*Is everything there\?$/);
  assert.deepEqual(restored.problems[0].actions.map((a) => [a.to, a.needs]), [["snapshots/confirm", "databases.destroy"], ["snapshots/undo", "databases.destroy"]]);
  assert.equal(summary(db({ state: "stopped", instances: [one, two] })).problems.length, 2);
  // Gone back, with what was restored still there
  const back = summary(db({ instances: [{ ...one, role: "primary" }, { ...two, role: "retired" }] }));
  assert.match(back.problems[0].title, /still on the node/);
  assert.equal(summary(db({ instances: [two], status: [on] })).level, "ok");
});

test("a restore reads as what it does", () => {
  const restore = { database: "shop-db", target: "node" as const, moment: "2026-12-24T09:29:00Z", snapshot: "x" };
  assert.match(what(op({ kind: "restore", params: { restore } })), /^Restored to /);
  assert.match(what(op({ params: { restore } })), /^Restored from shop-db as of /);
  const p = progress("shop-db", running({ kind: "restore", params: { restore }, phase: "switch",
    phases: ["image", "network", "volumes", "restore", "snapshot", "start", "users", "switch", "publish", "container", "ready", "refuse", "tidy"] }));
  assert.deepEqual([p.phases.length, p.at], [5, 4]);
  assert.match(p.title, /^Restoring shop-db to /);
  assert.equal(progress("copy", op({ status: "undoing", params: { restore } })).title, "Cleaning up after restoring copy failed");
  // Trying again is from the database it came from, not an empty one
  const failed = summary(db({ name: "copy", state: "failed", message: "no room", operations: [op({ status: "failed", params: { restore } })] }));
  assert.equal(failed.problems[0].actions[0].to, "#/databases/shop-db/snapshots/restore");
  assert.match(failed.problems[0].text, /Nothing changed in shop-db\.$/);
  const damaged = summary(db({ operations: [op({ params: { restore }, message: "Some of the restored data is damaged: heap table x" })] }));
  assert.deepEqual([damaged.text, damaged.problems[0].text], ["damaged data", "Heap table x."]);
  assert.equal(snapshotWhy(snap({ reason: "restore" })), "before a restore");
});

test("a hole in one place doesn't matter when another has that time", () => {
  const day = (n: number) => `2026-12-${String(n).padStart(2, "0")}T00:00:00Z`;
  const ms = (n: number) => new Date(day(n)).getTime();
  const s3 = (gaps: SnapshotTarget["gaps"], to = 20) => place({ kind: "s3", from: day(1), to: day(to), gaps });
  const node = place({ from: day(13), to: day(20), gaps: [] });
  assert.deepEqual(restorable([]), []);
  assert.deepEqual(restorable([place({ from: undefined, to: undefined })]), []);
  assert.deepEqual(restorable([node, s3([{ from: day(14), to: day(15) }])]), [[ms(1), ms(20)]]);
  assert.deepEqual(restorable([node, s3([{ from: day(5), to: day(6) }])]), [[ms(1), ms(5)], [ms(6), ms(20)]]);
  // S3 has just been added: what it has ends a moment before the node's begins
  assert.deepEqual(restorable([place({ from: day(9), to: day(10), gaps: [] }), s3([], 8)]), [[ms(1), ms(10)]]);
  // S3 was away for longer than the node keeps
  assert.deepEqual(restorable([node, s3([{ from: day(10) }], 10)]), [[ms(1), ms(10)], [ms(13), ms(20)]]);
});

test("a sentence begins with a capital, but not a host's name", () => {
  assert.deepEqual([sentence("no room. "), sentence("s3.example.com doesn't answer"), sentence("")], ["No room.", "s3.example.com doesn't answer.", ""]);
});

test("an import says what it copies, and where from", () => {
  const params = { import: { app: "notes", environment: "prod", source: "app", database: "notes" } };
  assert.equal(what(op({ kind: "import", params })), "Imported app from notes/prod");
  const now = running({ kind: "import", params, phase: "copy", phases: ["look", "copy", "compare"] });
  const p = progress("main", now);
  assert.deepEqual([p.title, p.phases, p.at], ["Importing app from notes/prod", ["Check the source again", "Copy it", "Count its rows, there and here"], 1]);
  assert.equal(progress("main", { ...now, status: "undoing" }).title, "Cleaning up after the import failed");
  assert.equal(what(op({ kind: "import", params: { import: { address: "db.example.com:5432", source: "shop", database: "shop" } } })), "Imported shop from db.example.com:5432");
});

test("an upgrade says where it goes, and that it goes back", () => {
  const upgrade = { from: "18.6", to: "18.7" };
  const phases = ["image", "try", "snapshot", "switch", "ready", "check"];
  const s = summary(db({ operations: [running({ kind: "upgrade", phase: "ready", phases, params: { upgrade } })] }));
  assert.equal(s.running?.title, "Upgrading shop-db to 18.7");
  assert.equal(s.running?.phases.length, 5);
  assert.match(s.running!.phases[s.running!.at], /^Start it/);
  const back = summary(db({ operations: [op({ kind: "upgrade", status: "undoing", finished_at: undefined, phase: "ready", params: { upgrade }, message: "it didn't answer in time" })] }));
  assert.equal(back.text, "going back");
  assert.match(back.running!.title, /^Going back to 18\.6/);
  const failed = summary(db({ operations: [op({ kind: "upgrade", status: "failed", params: { upgrade }, message: "it didn't answer in time. PostgreSQL 18.6 is back" })] }));
  assert.equal(failed.problems[0].title, "Upgrading shop-db to 18.7 failed.");
  assert.match(failed.problems[0].text, /18\.6 is back\.$/);
  assert.equal(what(op({ kind: "upgrade", params: { upgrade } })), "Upgraded from 18.6 to 18.7");
  assert.equal(snapshotWhy(snap({ reason: "upgrade" })), "before an upgrade");
});

const withReplica = (r: Partial<DatabaseInstance>, d: Partial<DatabaseDetails> = {}) => db({
  instances: [db().instances[0], { number: 2, server: "tor-2", role: "replica", volume: "v2", state: "streaming", reads: true, ...r }], ...d,
});

test("a replica says what it does", () => {
  const cases: [Partial<DatabaseInstance>, string, string][] = [
    [{}, "ok", "up to date"],
    [{ reads: false, lag_seconds: 90 }, "warn", "behind"],
    [{ state: "catching-up" }, "warn", "catching up"],
    [{ state: "unreachable", message: "no route to host" }, "bad", "doesn't answer"],
    [{ state: "lost" }, "bad", "can't catch up"],
    [{ state: "copying", reads: false }, "busy", "being copied"],
    // One that was just added
    [{ state: undefined, reads: false }, "busy", "being copied"],
  ];
  for (const [r, level, text] of cases) {
    const d = withReplica(r);
    const s = replicaState(d, d.instances[1]);
    assert.deepEqual([s.level, s.text], [level, text]);
  }
  const off = withReplica({ state: "stopped" }, { state: "stopped" });
  assert.equal(replicaState(off, off.instances[1]).level, "off");
  assert.deepEqual([0, 1, 90, 150, 7300, 400_000].map(behind), ["under a second", "1 second", "90 seconds", "3 minutes", "2 hours", "5 days"]);
});

test("a replica that is lost or late is a problem of the database, not one that restarts", () => {
  const ago = (s: number) => new Date(Date.now() - s * 1000).toISOString();
  assert.equal(summary(withReplica({})).level, "ok");
  assert.equal(summary(withReplica({ state: "stopped", streamed_at: ago(30) })).level, "ok");
  const lost = summary(withReplica({ state: "lost", reads: false, message: "the primary no longer has what it needs" }));
  assert.deepEqual([lost.level, lost.text, lost.problems[0].kind, lost.problems[0].actions[0].to], ["warn", "replica lost", "error", "replicas"]);
  assert.match(lost.problems[0].text, /^The primary no longer has what it needs\. shop-db itself isn't touched/);
  const again = op({ kind: "replica-rebuild", status: "failed", message: "no room", params: { node: "tor-2" } });
  assert.equal(summary(withReplica({ state: "lost", message: "copying it again failed: no room" }, { operations: [again] })).problems.length, 1);
  assert.equal(summary(withReplica({ state: "unreachable", streamed_at: ago(600) })).text, "replica stopped");
  assert.equal(summary(withReplica({ lag_seconds: 3600, reads: false })).text, "replica behind");
  // The primary being gone is what matters
  assert.equal(summary(withReplica({ state: "no-primary" }, { status: [{ ...healthy, container: "unknown", healthy: false }] })).level, "bad");
  assert.equal(summary(withReplica({ state: "stopped" }, { state: "stopped" })).text, "stopped");
});

test("replica changes read as what they do", () => {
  const params = { node: "tor-2" };
  assert.equal(what(op({ kind: "replica-add", params })), "Added a replica on tor-2");
  const p = progress("shop-db", running({ kind: "replica-add", params, phases: ["image", "network", "volumes", "copy", "publish", "container", "ready", "follow"], phase: "copy" }));
  assert.deepEqual([p.title, p.phases, p.at], ["Adding a replica on tor-2", ["Get PostgreSQL", "Make its volumes", "Copy the primary's data", "Start it", "Catch up with the primary"], 2]);
  assert.equal(progress("shop-db", running({ kind: "replica-add", status: "undoing", params })).title, "Cleaning up after adding a replica failed");
});

test("a disk that fills up and connections that run out are said once there is an alert", () => {
  const at = (days: number) => new Date(Date.now() + days * 86_400_000 - 1000).toISOString();
  const m = { ...db().monitoring, disk_full_at: at(9), disk_free_bytes: 21 * 2 ** 30, disk_grows_bytes: 2.3 * 2 ** 30, grows_bytes: 2 ** 30 };
  assert.equal(summary(db({ monitoring: m })).level, "ok");
  let s = summary(db({ monitoring: { ...m, disk_soon: true } }));
  assert.deepEqual([s.level, s.text, s.problems[0].kind, s.problems[0].title], ["warn", "disk fills up", "warning", "The disk of tor-1 is full in about 9 days."]);
  assert.equal(s.problems[0].text, "21.0 GiB free, and 2.3 GiB more are used each day, 1.0 GiB of it by shop-db's data.");
  s = summary(db({ monitoring: { ...m, disk_soon: true, disk_full_at: at(1), connections_high: true } }));
  assert.deepEqual(s.problems.map((p) => p.kind), ["error", "warning"]);
  assert.match(s.problems[0].title, /within a day/);
  assert.match(s.problems[1].text, /^0 of 100\./);
});

test("a replica is late by the database's own limit", () => {
  const instances = [...db().instances, { number: 2, server: "tor-2", role: "replica", volume: "v", state: "streaming" as const, lag_seconds: 400 }];
  const limit = (lag_minutes: number) => ({ ...db().monitoring, alerts: { ...db().monitoring.alerts, lag_minutes } });
  assert.equal(summary(db({ instances, monitoring: limit(5) })).text, "replica behind");
  assert.equal(summary(db({ instances, monitoring: limit(10) })).text, "running");
});

test("numbers and axes of the charts", () => {
  assert.deepEqual([0, 0.94, 90, 600, 18_000].map(lag), ["0 s", "0.9 s", "90 s", "10 min", "5 h"]);
  assert.equal(fullIn(undefined), undefined);
  const said = (a: ReturnType<typeof axis>) => a.ticks.map(a.unit);
  assert.deepEqual(said(axis(0)), ["0", "1", "2"]);
  assert.deepEqual(said(axis(47)), ["0", "30", "60"]);
  assert.deepEqual(said(axis(12.4 * 2 ** 30, SIZES)), ["0", "10 GiB", "20 GiB"]);
  assert.deepEqual(said(axis(8 * 2 ** 20, SIZES)), ["0", "5 MiB", "10 MiB"]);
  assert.deepEqual(said(axis(0.3, TIMES)), ["0", "1 s", "2 s"]);
  assert.deepEqual(said(axis(110, TIMES)), ["0", "100 s", "200 s"]);
  assert.deepEqual(said(axis(500, TIMES)), ["0", "5 min", "10 min"]);
});

test("a promotion says what it does, and by force doesn't claim to stop the primary", () => {
  const promotion = { from: "tor-1", old: 1 };
  const phases = ["prepare", "fence", "compare", "promote", "switch", "rejoin"];
  const planned = running({ kind: "promote", phases, phase: "promote", params: { node: "tor-2", promotion } });
  const p = progress("shop-db", planned);
  assert.deepEqual([p.title, p.phases.length, p.phases[p.at]], ["Promoting the replica on tor-2", 6, "Let it take writes"]);
  const f = progress("shop-db", { ...planned, params: { node: "tor-2", promotion: { ...promotion, force: true } } });
  assert.deepEqual([f.phases, f.at], [["Prepare its snapshots", "Let it take writes", "Move the name to it"], 1]);
  assert.equal(progress("shop-db", { ...planned, status: "undoing" }).title, "Going back to the primary on tor-1");
  assert.equal(what(op({ kind: "promote", params: { node: "tor-2", promotion } })), "Promoted the replica on tor-2");
});

test("a lost primary offers the replica that heard from it last", () => {
  const gone = { status: [{ ...healthy, container: "unknown", healthy: false }] };
  const one = db().instances[0];
  const r = (number: number, server: string, more: Partial<DatabaseInstance>): DatabaseInstance => ({ number, server, role: "replica", volume: "v", state: "no-primary", ...more });
  const to = (instances: DatabaseInstance[]) => summary(db({ ...gone, instances })).problems[0].actions.map((a) => a.to);
  assert.deepEqual(to([one, r(2, "tor-2", { streamed_at: "2026-12-24T10:00:00Z" }), r(3, "mtl-1", { streamed_at: "2026-12-24T10:05:00Z" })]), ["replicas/promote-3"]);
  assert.deepEqual(to([one, r(2, "tor-2", { state: "copying" }), r(3, "mtl-1", { state: "outdated" })]), []);
  assert.deepEqual(to([one]), []);
  assert.equal(promotable(r(2, "tor-2", { state: undefined })), false);
});

test("an old primary that may still run is a problem until it's seen stopped", () => {
  const old = (more: Partial<DatabaseInstance>): DatabaseInstance => ({ ...db().instances[0], role: "fenced", retired_at: "2026-12-24T10:00:00Z", ...more });
  const now: DatabaseInstance = { number: 2, server: "tor-2", role: "primary", volume: "v2" };
  const of = (i: DatabaseInstance) => summary(db({ instances: [i, now], status: [{ ...healthy, number: 2 }] }));
  const s = of(old({ fence: "pending" }));
  assert.deepEqual([s.level, s.text, s.problems[0].kind], ["warn", "old primary not stopped", "error"]);
  assert.match(s.problems[0].text, /^tor-2 was promoted by force/);
  assert.equal(of(old({ fence: "stopped" })).level, "ok");
  assert.equal(of(old({ fence: "kept" })).level, "ok");
  assert.deepEqual(["pending", "stopped", "kept"].map((fence) => fenceState(old({ fence: fence as "kept" })).level), ["bad", "busy", "off"]);
  assert.match(fenceState(old({ fence: "kept", message: "no room there" })).note, /^Kept until .*No room there$/);
});

test("the worst is said first, also before a change that failed", () => {
  const s = summary(db({
    operations: [op({ kind: "configure", status: "failed", params: { changed: ["work_mem"] }, message: "it didn't start" })],
    snapshots: { targets: [place(), place({ kind: "s3", state: "paused", message: "no answer" })], last: snap(), overdue: false },
  }));
  assert.deepEqual(s.problems.map((p) => [p.kind, p.title]), [["error", "Snapshots to S3 are paused."], ["warning", "Changing work_mem failed."]]);
  assert.equal(s.text, "S3 paused");
});

test("a second copy is a replica that has all of it, or S3 once something is there", () => {
  const replica = (state: DatabaseInstance["state"]) => db({ instances: [...db().instances, { number: 2, server: "tor-2", role: "replica", volume: "w", state }] });
  const s3 = (t: Partial<SnapshotTarget>) => db({ snapshots: { targets: [place(), place({ kind: "s3", ...t })], overdue: false } });
  assert.equal(copied(db()), false);
  assert.equal(copied(replica("streaming")), true);
  assert.equal(copied(replica("copying")), false);
  assert.equal(copied(s3({})), false);
  assert.equal(copied(s3({ from: "2026-12-20T03:00:00Z" })), true);
});

test("with no snapshot at all, that's what is said, not that a time is missing", () => {
  assert.match(restoreFrom([place()], NaN).why, /no snapshot/);
  assert.equal(restoreFrom([place({ from: "2026-12-20T03:00:00Z", to: "2026-12-21T03:00:00Z" })], NaN).why, "Choose a time");
});

test("a restored copy never gets the name of the one it is of", () => {
  assert.equal(copyName("shop-db"), "shop-db-restored");
  for (const name of ["a".repeat(40), `${"a".repeat(30)}-${"b".repeat(9)}`]) {
    assert.notEqual(copyName(name), name);
    assert.equal(nameProblem(copyName(name)), "");
  }
});
