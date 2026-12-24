// What the Databases pages say of a managed database: how it is in a word,
// what's wrong and where that's solved, and what is being done to it. The
// API answers with facts; the words are here, in one place for every page.
import type { DatabaseDetails, DatabaseInstance, DatabaseLink, DatabaseOperation, DatabaseSnapshot, DatabaseStatus, DatabaseUser, ManagedDatabase, MonitorSummary, SnapshotSummary, SnapshotTarget } from "./api";
import { bytes } from "./format.ts";
import type { Level, Running } from "./components/ui/state";

// "start", "remove" and "test-s3" do it at once; the others are a tab or drawer of the
// database, "new" with its settings filled in, or an address
export interface Action {
  label: string;
  to: string;
  // Who may: databases.manage, databases.destroy, or whoever sees it
  needs?: "databases.manage" | "databases.destroy";
}

export interface Problem {
  kind: "error" | "warning";
  title: string;
  text: string;
  actions: Action[];
}

export interface Summary {
  level: Level;
  // For the list: what's wrong, not "running"
  text: string;
  problems: Problem[];
  running?: Running & { id: number };
}

export const primary = (d: ManagedDatabase) => d.instances.find((i) => i.role === "primary");
export const replicas = (d: ManagedDatabase) => d.instances.filter((i) => i.role === "replica");
// Primaries that another one took the place of by force
export const fenced = (d: ManagedDatabase) => d.instances.filter((i) => i.role === "fenced");
// Those that have a whole copy of the data
export const promotable = (r: DatabaseInstance) => r.role === "replica" && !!r.state && !["copying", "outdated"].includes(r.state);
// Until when the data of an old primary stays (KeepFenced)
const keptUntil = (i: DatabaseInstance) => (i.retired_at ? new Date(new Date(i.retired_at).getTime() + 7 * 86_400_000).toISOString() : "");
// What a restore in place replaced, until someone confirms it
export const retired = (d: ManagedDatabase) => d.instances.find((i) => i.role === "retired");
// After going back, when no snapshot could be taken: it's what was restored
export const wentBack = (d: ManagedDatabase) => (retired(d)?.number ?? 0) > (primary(d)?.number ?? 0);
export const statusOf = (d: Partial<Pick<DatabaseDetails, "status">> & ManagedDatabase): DatabaseStatus | undefined =>
  d.status?.find((s) => s.number === primary(d)?.number);

// With the minor version: what runs, or else what its image has
export function version(d: Partial<Pick<DatabaseDetails, "status">> & ManagedDatabase): string {
  return statusOf(d)?.health?.version ?? /:(\d+\.\d+)/.exec(d.image)?.[1] ?? d.version;
}

// Whether there is a server to have tabs for: not while it's created, nor
// when that failed or it was destroyed
export const usable = (d: ManagedDatabase) => !["creating", "failed", "destroying", "destroyed"].includes(d.state);

export const consumer = (l: { app: string; environment: string }) => `${l.app}/${l.environment}`;
export const linked = (d: DatabaseDetails) => d.links.filter((l) => l.state === "linked");

// "a", "a and b", "a, b and c"
export function names(list: string[]): string {
  return list.length < 2 ? (list[0] ?? "") : `${list.slice(0, -1).join(", ")} and ${list[list.length - 1]}`;
}

// The same for a title: the first three when there are more
const few = (list: string[]) => (list.length > 4 ? names([...list.slice(0, 3), `${list.length - 3} more settings`]) : names(list));

// An image's digest says nothing to a reader; the log keeps it
const short = (s: string) => s.replace(/@sha256:[0-9a-f]+/g, "");
// A name that begins it stays as it is: s3.example.com
export const sentence = (s: string) =>
  s ? `${/^[a-z0-9-]+\.[a-z0-9]/.test(s) ? s[0] : s[0].toUpperCase()}${short(s.slice(1)).replace(/[\s.]+$/, "")}.` : "";

// Why its name can't be used, as internal/managed's CheckName
export function nameProblem(name: string): string {
  if (name.length > 40) return "40 characters at most";
  if (!/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(name)) return "Lowercase letters, digits and dashes, starting and ending with a letter or digit";
  if (name.endsWith("-ro")) return "Names ending in -ro are for replicas";
  if (["options", "preflight", "new"].includes(name)) return `${name} can't be used as a name`;
  return "";
}

// What a restored copy is called at first, never as the one it is of
export const copyName = (name: string) => `${name.slice(0, 31).replace(/-+$/, "")}-restored`;

// Whether it's still there when its node is lost
export const copied = (d: ManagedDatabase & Partial<Pick<DatabaseDetails, "snapshots">>) =>
  replicas(d).some(promotable) || !!d.snapshots?.targets.some((t) => t.kind === "s3" && t.from);

// Why a database in a server, or a user, can't be called so, as the driver
export function innerProblem(name: string): string {
  if (name.length > 60) return "60 characters at most";
  if (!/^[a-z0-9_][a-z0-9_-]*$/.test(name)) return "Lowercase letters, digits, dashes and underscores, not starting with a dash";
  if (["postgres", "template0", "template1", "public", "none"].includes(name) || /^(pg|docktrine)_/.test(name)) return `${name} is taken by PostgreSQL or Docktrine`;
  if (/_[ab]$/.test(name)) return "Names ending in _a or _b are for apps' sign-ins";
  return "";
}

export function mayWords(u: DatabaseUser): string {
  if (u.kind === "other") return "whatever it was given";
  return `${u.kind === "app" ? "own" : u.rights === "write" ? "read and write" : "read"} ${u.database ?? ""}`.trim();
}

// The settings that a form changes: from what is changed now and the form's
// rows. A row that was removed or emptied goes back to the preset
export function settingChanges(now: { name: string; value: string }[], rows: { name: string; value: string }[]): Record<string, string | null> {
  const out: Record<string, string | null> = {};
  const wanted = new Map(rows.filter((r) => r.name.trim()).map((r) => [r.name.trim().toLowerCase(), r.value.trim()]));
  for (const { name, value } of now) {
    const v = wanted.get(name);
    if (v !== value) out[name] = v || null;
  }
  for (const [name, value] of wanted) if (value && !now.some((s) => s.name === name)) out[name] = value;
  return out;
}

// What an operation did, does, or was to do
export function what(op: DatabaseOperation): string {
  const app = op.params.app ? consumer({ app: op.params.app, environment: op.params.environment ?? "" }) : "";
  const kept = op.params.delete_data ? " with its data" : ", data kept";
  const from = op.params.restore;
  const copy = op.params.import;
  const source = copy ? `${copy.source} from ${copy.app ? consumer({ app: copy.app, environment: copy.environment ?? "" }) : copy.address}` : "a database";
  const up = op.params.upgrade;
  const on = op.params.node ?? "another node";
  const [done, doing] = {
    create: from ? [`Restored from ${from.database} as of ${moment(from.moment)}`, `Restoring it from ${from.database}`] : ["Created", "Creating it"],
    start: ["Started", "Starting it"],
    stop: ["Stopped", "Stopping it"],
    restart: ["Restarted", "Restarting it"],
    configure: op.params.changed?.length
      ? [`Changed ${few(op.params.changed)}`, `Changing ${few(op.params.changed)}`]
      : ["Memory and CPUs changed", "Changing memory and CPUs"],
    destroy: [`Destroyed${kept}`, `Destroying it${kept}`],
    link: [`Linked ${app}`, `Linking ${app}`],
    unlink: app ? [`Unlinked ${app}`, `Unlinking ${app}`] : ["Closed links of removed apps", "Closing links of removed apps"],
    rotate: [`New password for ${app}`, `Changing the password of ${app}`],
    restore: [`Restored to ${from ? moment(from.moment) : ""}`, `Restoring it to ${from ? moment(from.moment) : ""}`],
    "restore-confirm": ["Deleted the data that a restore replaced", "Deleting the data that a restore replaced"],
    "restore-undo": ["Went back to before the restore", "Putting it back to before the restore"],
    import: [`Imported ${source}`, `Importing ${source}`],
    upgrade: [`Upgraded from ${up?.from} to ${up?.to}`, `Upgrading it to ${up?.to}`],
    "replica-add": [`Added a replica on ${on}`, `Adding a replica on ${on}`],
    "replica-rebuild": [`Built the replica on ${on} again`, `Building the replica on ${on} again`],
    "replica-remove": [`Removed the replica on ${on}`, `Removing the replica on ${on}`],
    promote: [`Promoted the replica on ${on}`, `Promoting the replica on ${on}`],
  }[op.kind];
  return op.status === "succeeded" ? done : doing;
}

export function opState(op: DatabaseOperation): { level: Level; text: string } {
  return {
    running: { level: "busy" as const, text: "running" },
    undoing: { level: "busy" as const, text: ["configure", "upgrade", "promote"].includes(op.kind) ? "going back" : "cleaning up" },
    succeeded: { level: "ok" as const, text: "done" },
    failed: { level: "bad" as const, text: "failed" },
  }[op.status];
}

// Phases as steps someone recognizes; those with the same words are one
const place = "Put it in its place: apps can't connect for a few seconds";
const replica = {
  stop: "Stop it", image: "Get PostgreSQL", network: "Make its volumes", volumes: "Make its volumes", copy: "Copy the primary's data",
  publish: "Start it", container: "Start it", ready: "Start it", follow: "Catch up with the primary",
};
const steps: Partial<Record<DatabaseOperation["kind"], Record<string, string>>> = {
  create: {
    image: "Get PostgreSQL", network: "Make its volumes", volumes: "Make its volumes", init: "Make an empty cluster", restore: "Restore and check the data",
    publish: "Start it", container: "Start it", ready: "Wait until it answers",
  },
  start: { image: "Prepare", network: "Prepare", volumes: "Prepare", publish: "Start it", container: "Start it", ready: "Wait until it answers" },
  stop: { stop: "Stop it", replicas: "Stop its replicas" },
  restart: { stop: "Stop it", image: "Start it", network: "Start it", volumes: "Start it", publish: "Start it", container: "Start it", ready: "Wait until it answers" },
  configure: { try: "Try them on an empty server", apply: "Apply them", ready: "Wait until it answers" },
  destroy: { replicas: "Remove its replicas", stop: "Stop it", container: "Remove the server", network: "Remove the server", data: "Delete its data" },
  link: {
    image: "Check the server", network: "Check the server", volumes: "Check the server", publish: "Check the server",
    container: "Check the server", ready: "Check the server", access: "Make its database and user", open: "Let it through the firewall",
  },
  unlink: { open: "Close the firewall", access: "Turn off its user" },
  restore: {
    image: "Prepare", network: "Prepare", volumes: "Prepare", restore: "Restore and check the data, beside it", snapshot: "Take a snapshot of now",
    start: "Start the restored one", users: "Start the restored one", switch: place, publish: place, container: place, ready: place, refuse: place, tidy: place,
  },
  "restore-confirm": { data: "Delete it" },
  import: { look: "Check the source again", copy: "Copy it", compare: "Count its rows, there and here" },
  "restore-undo": {
    snapshot: "Take a snapshot of now", start: "Start the one from before", users: "Start the one from before",
    switch: place, publish: place, container: place, ready: place, refuse: place, tidy: place,
  },
  upgrade: {
    image: "Get the new version", try: "Try it on an empty server", snapshot: "Take a snapshot", replicas: "Upgrade its replicas",
    switch: "Start it: apps can't connect for a few seconds", ready: "Start it: apps can't connect for a few seconds", check: "Check it",
  },
  "replica-add": replica,
  "replica-rebuild": replica,
  "replica-remove": { remove: "Delete its copy of the data" },
  promote: {
    prepare: "Prepare its snapshots", fence: "Stop the primary", compare: "Check that nothing is missing", promote: "Let it take writes",
    switch: "Move the name to it", rejoin: "Make the old primary a replica",
  },
  rotate: { password: "Set a new password", deploy: "Deploy the app", retire: "End the old password" },
};

// By force the primary can't be stopped, nor compared with
const forced: Record<string, string> = { prepare: "Prepare its snapshots", fence: "Let it take writes", compare: "Let it take writes", promote: "Let it take writes", switch: "Move the name to it", rejoin: "Move the name to it" };

// Without the time
const lastLine = (log: string) => short((log.trimEnd().split("\n").pop() ?? "").replace(/^\d\d:\d\d:\d\d /, ""));

export function progress(name: string, op: DatabaseOperation): Running & { id: number } {
  const title = what(op).replace(/\bit\b/, name);
  if (op.status === "undoing" && op.kind === "configure") {
    return { id: op.id, title: `Putting back the settings that ${name} had`, phases: ["Go back to the old settings"], at: 0, since: op.created_at, note: sentence(op.message ?? "") };
  }
  if (op.status === "undoing" && op.kind === "upgrade") {
    const { from, to } = op.params.upgrade!;
    return { id: op.id, title: `Going back to ${from}, as ${to} doesn't work`, phases: [`Start ${from} on the same data`], at: 0, since: op.created_at, note: sentence(op.message ?? "") };
  }
  if (op.status === "undoing" && op.kind === "promote") {
    return { id: op.id, title: `Going back to the primary on ${op.params.promotion?.from}`, phases: ["Start it again"], at: 0, since: op.created_at, note: sentence(op.message ?? "") };
  }
  if (op.status === "undoing") {
    const failed = op.kind === "replica-add" ? "adding a replica" : op.kind === "import" ? "the import" : op.kind === "restore-undo" ? "going back" : op.kind === "restore" || op.params.restore ? `restoring ${name}` : `creating ${name}`;
    return { id: op.id, title: `Cleaning up after ${failed} failed`, phases: ["Remove what was made"], at: 0, since: op.created_at, note: sentence(op.message ?? "") };
  }
  const phases: string[] = [];
  let at = 0;
  for (const p of op.phases ?? []) {
    const step = (op.params.promotion?.force ? forced : steps[op.kind])?.[p] ?? p;
    if (phases[phases.length - 1] !== step) phases.push(step);
    if (p === op.phase) at = phases.length - 1;
  }
  return { id: op.id, title, phases, at, since: op.created_at, note: lastLine(op.log) || undefined };
}

export const moment = (iso: string) => new Date(iso).toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
// With the seconds, where they matter
export const second = (iso: string) => new Date(iso).toLocaleString(undefined, { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit", second: "2-digit" });

// The daily time is UTC in the API, and the reader's own on the screen
export function localTime(utc: string, now = new Date()): string {
  const [h, m] = utc.split(":").map(Number);
  const d = new Date(Date.UTC(now.getFullYear(), now.getMonth(), now.getDate(), h, m));
  return `${String(d.getHours()).padStart(2, "0")}:${String(d.getMinutes()).padStart(2, "0")}`;
}
export function utcTime(local: string, now = new Date()): string {
  const [h, m] = local.split(":").map(Number);
  return new Date(now.getFullYear(), now.getMonth(), now.getDate(), h, m).toISOString().slice(11, 16);
}

export function snapshotWhy(s: DatabaseSnapshot): string {
  const own = { scheduled: "daily", manual: `by ${s.created_by || "someone"}`, restore: "before a restore", "restore-undo": "before going back", upgrade: "before an upgrade" };
  return s.note || own[s.reason];
}

export const targetName = (t: Pick<SnapshotTarget, "kind">) => (t.kind === "s3" ? "S3" : "On the node");

// The times a place can restore, without its gaps
export function spans(t: SnapshotTarget): [number, number][] {
  if (!t.from || !t.to) return [];
  const ms = (iso: string) => new Date(iso).getTime();
  const out: [number, number][] = [];
  let from: number | undefined = ms(t.from);
  for (const g of t.gaps) {
    if (from !== undefined) out.push([from, ms(g.from)]);
    from = g.to ? ms(g.to) : undefined;
  }
  if (from !== undefined) out.push([from, Math.max(from, ms(t.to))]);
  return out;
}

// The times that can be restored from one place or another. What is a hole
// in one of them doesn't matter when another has it
export function restorable(targets: SnapshotTarget[]): [number, number][] {
  const out: [number, number][] = [];
  // Those that are up to date go on, whenever each was looked at last
  const newest = Math.max(...targets.filter((t) => t.state === "ok" && t.to).map((t) => new Date(t.to!).getTime()));
  const all = targets.flatMap((t) => {
    const own = spans(t);
    if (t.state === "ok" && own.length && t.gaps.every((g) => g.to)) own[own.length - 1][1] = newest;
    return own;
  });
  for (const [a, b] of all.sort((x, y) => x[0] - y[0])) {
    const last = out[out.length - 1];
    if (last && a <= last[1]) last[1] = Math.max(last[1], b);
    else out.push([a, b]);
  }
  return out;
}

// The place a moment is restored from, or why none has it
export function restoreFrom(targets: SnapshotTarget[], at: number, now = Date.now()): { from?: SnapshotTarget; why: string } {
  const all = targets.flatMap(spans);
  if (!all.length) return { why: "There is no snapshot to restore from yet" };
  if (Number.isNaN(at)) return { why: "Choose a time" };
  if (at > now) return { why: "That time hasn't come yet" };
  const from = targets.find((t) => spans(t).some(([a, b]) => at >= a && at <= b));
  if (from) return { from, why: "" };
  const say = (ms: number) => second(new Date(ms).toISOString());
  const before = Math.max(...all.map(([, b]) => b).filter((b) => b < at));
  // Up to the whole second, which is what the field has
  const after = Math.ceil(Math.min(...all.map(([a]) => a).filter((a) => a > at)) / 1000) * 1000;
  if (before === -Infinity) return { why: `Too long ago: the oldest that works is ${say(after)}` };
  if (after === Infinity) return { why: `Not in the snapshots yet: the newest that works is ${say(before)}` };
  return { why: `Its log is missing for that moment. The nearest that work are ${say(before)} and ${say(after)}` };
}

export function targetState(t: SnapshotTarget): { level: Level; text: string } {
  if (t.unconfirmed) return { level: "warn", text: "waits for its key" };
  return {
    setup: { level: "busy" as const, text: "being set up" },
    ok: { level: "ok" as const, text: "up to date" },
    failing: { level: "bad" as const, text: "not set up" },
    behind: { level: "warn" as const, text: "behind" },
    filling: { level: "bad" as const, text: "behind, and filling the disk" },
    paused: { level: "bad" as const, text: "paused" },
  }[t.state];
}

// What's wrong with its snapshots, worst first, with a word for the list
function snapshotProblems(s: SnapshotSummary, node: string): (Problem & { word: string })[] {
  const list: (Problem & { word: string })[] = [];
  const see: Action = { label: "See the snapshots", to: "snapshots" };
  const test: Action = { label: "Test the connection", to: "test-s3", needs: "databases.manage" };
  for (const t of s.targets) {
    const why = sentence(t.message ?? "");
    if (t.kind === "s3") {
      if (t.state === "paused") {
        list.push({
          word: "S3 paused", kind: "error", title: "Snapshots to S3 are paused.",
          text: `${why} The node still keeps its own copy. S3 goes on by itself with a snapshot; the time between can't be restored from it.`, actions: [test, see],
        });
      } else if (t.state === "filling") {
        list.push({ word: "S3 behind", kind: "error", title: "Its log doesn't get to S3, and fills the disk.", text: `${why} S3 is paused before the disk is full.`, actions: [test, see] });
      } else if (t.state === "behind") {
        list.push({ word: "S3 behind", kind: "warning", title: "Its newest changes aren't in S3.", text: `${why} If ${node} is lost now, so are they.`, actions: [test, see] });
      } else if (t.state === "failing") {
        list.push({ word: "S3 doesn't work", kind: "warning", title: "Snapshots can't be sent to S3.", text: `${why} It's tried again every minute.`, actions: [test, see] });
      }
      continue;
    }
    if (t.state === "paused") {
      list.push({
        word: "snapshots paused", kind: "error", title: "Snapshots are paused, so that it keeps running.",
        text: `${why} They go on by themselves once there is room. What's written until then can't be restored.`, actions: [see],
      });
    } else if (t.state === "filling") {
      list.push({ word: "filling the disk", kind: "error", title: "Its log isn't archived, and fills the disk.", text: why, actions: [see] });
    } else if (t.state === "behind") {
      list.push({ word: "archiving is behind", kind: "warning", title: "It can't be restored to its newest state.", text: why, actions: [see] });
    } else if (t.state === "failing") {
      list.push({ word: "no snapshots", kind: "warning", title: "Snapshots couldn't be set up.", text: `${why} It's tried again every minute.`, actions: [see] });
    }
  }
  const paused = s.targets.some((t) => t.kind === "node" && t.state === "paused");
  const good = s.last ? `The last good one is from ${moment(s.last.started_at)}.` : "There is no good one yet.";
  if (s.failed && !paused) {
    list.push({ word: "snapshot failed", kind: "warning", title: s.failed.target === "s3" ? "The last snapshot to S3 failed." : "The last snapshot failed.", text: `${sentence(s.failed.message ?? "")} ${good}`, actions: [see] });
  } else if (s.overdue) {
    list.push({ word: "snapshot overdue", kind: "warning", title: "The daily snapshot wasn't taken.", text: good, actions: [see] });
  } else if (s.last?.message) {
    list.unshift({
      word: "damaged data", kind: "error", title: "The last snapshot found damaged data.",
      text: `PostgreSQL's checksums don't match in some of it, which mostly means that the disk of ${node} is failing. An older snapshot may still be whole.`, actions: [see],
    });
  }
  return list;
}

// How far it's behind, in words
export function behind(seconds: number): string {
  if (seconds < 1) return "under a second";
  const [n, unit] = seconds < 120 ? [seconds, "second"] : seconds < 7200 ? [seconds / 60, "minute"] : seconds < 172_800 ? [seconds / 3600, "hour"] : [seconds / 86_400, "day"];
  const whole = Math.round(n);
  return `${whole} ${unit}${whole === 1 ? "" : "s"}`;
}

// The same, short: for a number on its own
export function lag(seconds: number): string {
  if (seconds < 0.1) return "0 s";
  if (seconds < 120) return `${seconds < 10 ? Math.round(seconds * 10) / 10 : Math.round(seconds)} s`;
  return seconds < 7200 ? `${Math.round(seconds / 60)} min` : `${Math.round(seconds / 3600)} h`;
}

// In how many days its disk is full; undefined when that isn't known, or in
// more than a year
export function fullIn(m: MonitorSummary | undefined, now = Date.now()): number | undefined {
  return m?.disk_full_at ? Math.max(0, Math.ceil((new Date(m.disk_full_at).getTime() - now) / 86_400_000)) : undefined;
}

// A chart's axis from 0: a round number above the highest value that halves
// well, in the largest unit that fits
export const SIZES: [number, string][] = [[1, "B"], [1024, "KiB"], [1024 ** 2, "MiB"], [1024 ** 3, "GiB"], [1024 ** 4, "TiB"]];
export const TIMES: [number, string][] = [[1, "s"], [60, "min"], [3600, "h"]];
export function axis(highest: number, units: [number, string][] = [[1, ""]]): { max: number; ticks: number[]; unit: (v: number) => string } {
  const [size, name] = [...units].reverse().find(([n]) => highest >= n * (units === TIMES ? 2 : 1)) ?? units[0];
  let step = 1;
  const above = () => [2, 4, 6, 10].map((n) => n * step).find((n) => n * size >= highest);
  while (!above()) step *= 10;
  const max = above()! * size;
  return { max, ticks: [0, max / 2, max], unit: (v) => (v ? `${v / size} ${name}`.trim() : "0") };
}

export function replicaState(d: ManagedDatabase, r: DatabaseInstance): { level: Level; text: string; note: string } {
  const why = sentence(r.message ?? "").slice(0, -1);
  // It was stopped with its primary
  if (d.state === "stopped" && r.state !== "lost") return { level: "off", text: "stopped", note: "" };
  switch (r.state) {
    case "streaming":
      if (!r.reads) return { level: "warn", text: "behind", note: "Nobody reads from it until it's less behind" };
      return { level: "ok", text: "up to date", note: why };
    case "catching-up":
      return { level: "warn", text: "catching up", note: why || "It isn't connected to the primary, and takes what it missed" };
    case "stopped":
      return { level: "bad", text: "not running", note: why };
    case "unreachable":
      return { level: "bad", text: "doesn't answer", note: why };
    case "no-primary":
      return { level: "warn", text: "has no primary", note: `${primary(d)?.server ?? "The primary"} doesn't answer, so nothing new comes` };
    case "lost":
      return { level: "bad", text: "can't catch up", note: why };
    case "outdated":
      return { level: "busy", text: "to be copied again", note: "The primary was restored. It's copied again by itself" };
    default:
      return { level: "busy", text: "being copied", note: "" };
  }
}

// Of an old primary
export function fenceState(i: DatabaseInstance): { level: Level; text: string; note: string } {
  const why = sentence(i.message ?? "").slice(0, -1);
  switch (i.fence) {
    case "pending":
      return { level: "bad", text: "not confirmed stopped", note: `It's stopped the moment ${i.server} answers. Its data is kept, as it may have writes that nobody else has` };
    case "stopped":
      return { level: "busy", text: "stopped", note: why || `A new replica is being built on ${i.server}` };
    default:
      return { level: "off", text: "only its data", note: `Kept until ${moment(keptUntil(i))}, as it may have writes that nobody else has${why ? `. ${why}` : ""}` };
  }
}

function fenceProblems(d: ManagedDatabase): (Problem & { word: string })[] {
  const now = primary(d)?.server;
  return fenced(d).filter((i) => i.fence === "pending").map((i) => ({
    word: "old primary not stopped", kind: "error" as const, title: `The old primary on ${i.server} isn't confirmed stopped.`,
    text: `${now} was promoted by force${i.retired_at ? ` at ${moment(i.retired_at)}` : ""}, and ${d.name}.internal goes there. ${i.server} is stopped the moment it answers. Until then apps that run on ${i.server} itself may still write to the old one.`,
    actions: [{ label: "See both", to: "replicas" }],
  }));
}

// Of the replicas, worst first, with a word for the list. One that stops for
// a moment, as in a restart, is only in the tab
function replicaProblems(d: ManagedDatabase, late: number, now = Date.now()): (Problem & { word: string })[] {
  const see: Action = { label: "See the replicas", to: "replicas" };
  const bad: (Problem & { word: string })[] = [], slow: typeof bad = [];
  for (const r of replicas(d)) {
    const why = sentence(r.message ?? "");
    if (r.state === "lost") {
      bad.push({
        word: "replica lost", kind: "error", title: `The replica on ${r.server} can't catch up any more.`,
        text: `${why} ${d.name} itself isn't touched. Nobody reads from the replica until it's built again.`.trim(), actions: [{ ...see, label: "Build it again", needs: "databases.manage" }],
      });
    } else if (["stopped", "unreachable", "catching-up"].includes(r.state ?? "")) {
      if (r.streamed_at && now - new Date(r.streamed_at).getTime() < 3 * 60_000) continue;
      slow.push({
        word: "replica stopped", kind: "warning", title: `The replica on ${r.server} doesn't get the changes.`,
        text: `${why} ${r.streamed_at ? `It last did at ${moment(r.streamed_at)}.` : ""}`.trim(), actions: [see],
      });
    } else if (r.state === "streaming" && (r.lag_seconds ?? 0) > late) {
      slow.push({ word: "replica behind", kind: "warning", title: `The replica on ${r.server} is ${behind(r.lag_seconds!)} behind.`, text: "Nobody reads from it until it has caught up.", actions: [see] });
    }
  }
  return [...bad, ...slow];
}

// Its disk and its connections, once there is an alert about them
function measuredProblems(d: ManagedDatabase, m: MonitorSummary, s: DatabaseStatus | undefined, node: string): (Problem & { word: string })[] {
  const list: (Problem & { word: string })[] = [];
  const days = fullIn(m);
  if (m.disk_soon && days !== undefined) {
    list.push({
      word: "disk fills up", kind: days <= 3 ? "error" : "warning", title: `The disk of ${node} is full ${days <= 1 ? "within a day" : `in about ${days} days`}.`,
      text: `${bytes(m.disk_free_bytes)} free, and ${bytes(m.disk_grows_bytes)} more are used each day${(m.grows_bytes ?? 0) >= 2 ** 20 ? `, ${bytes(m.grows_bytes)} of it by ${d.name}'s data` : ""}.`,
      actions: [{ label: "See the growth", to: "monitoring" }],
    });
  }
  const h = s?.health;
  if (m.connections_high && h) {
    list.push({
      word: "connections run out", kind: "warning", title: "Most of its connections are taken.",
      text: `${h.connections} of ${h.max_connections}. Once none is left, apps can't connect.`,
      actions: [{ label: "See them over time", to: "monitoring" }],
    });
  }
  return list;
}

// A restore in place that nobody has confirmed: the data from before is
// still there, or, after going back, what was restored
function openRestore(d: ManagedDatabase): Problem | undefined {
  const now = primary(d);
  if (!retired(d) || !now) return;
  const act = (label: string, to: string): Action => ({ label, to: `snapshots/${to}`, needs: "databases.destroy" });
  if (wentBack(d)) {
    return {
      kind: "warning", title: "What was restored is still on the node.", text: `${d.name} went back to before the restore, and no snapshot could be taken of the restored data. It takes room until it's deleted.`,
      actions: [act("Delete the restored data", "confirm"), act("Restored data again", "undo")],
    };
  }
  return {
    kind: "warning", title: `Restored to ${now.restored_to ? moment(now.restored_to) : "an earlier moment"}. Is everything there?`,
    text: "The data from before the restore is kept until you say so, and you can go back to it. Going back loses what was written since.",
    actions: [act("Keep the restored data", "confirm"), act("Go back", "undo")],
  };
}

export function summary(d: ManagedDatabase & Partial<Pick<DatabaseDetails, "status" | "links" | "operations" | "snapshots" | "monitoring">>): Summary {
  const last = d.operations?.[0];
  const node = primary(d)?.server ?? "its node";
  const apps = (d.links ?? []).filter((l) => l.state === "linked").map(consumer);
  const problems: Problem[] = [];
  const start: Action = { label: "Start it", to: "start", needs: "databases.manage" };

  if (last && !last.finished_at) {
    const words = { creating: "being created", destroying: "being destroyed", running: "being changed" } as Record<string, string>;
    return { level: "busy", text: last.status === "undoing" ? opState(last).text : (words[d.state] ?? d.state), problems, running: progress(d.name, last) };
  }
  if (["creating", "starting", "stopping", "destroying"].includes(d.state)) {
    return { level: "busy", text: { creating: "being created", destroying: "being destroyed" }[d.state as string] ?? d.state, problems };
  }

  const from = d.operations?.find((o) => o.kind === "create")?.params.restore;
  if (d.state === "failed" && from) {
    problems.push({
      kind: "error", title: `It couldn't be restored from ${from.database}.`, text: `${sentence(d.message ?? "")} Everything made so far was removed. Nothing changed in ${from.database}.`.trim(),
      actions: [{ label: "Try again", to: `#/databases/${encodeURIComponent(from.database)}/snapshots/restore`, needs: "databases.manage" }, { label: "Remove it from the list", to: "remove", needs: "databases.destroy" }],
    });
    return { level: "bad", text: "couldn't be restored", problems };
  }
  if (d.state === "failed") {
    problems.push({
      kind: "error", title: "It couldn't be created.", text: `${sentence(d.message ?? "")} Everything made so far was removed.`.trim(),
      actions: [{ label: "Try again", to: "new", needs: "databases.manage" }, { label: "Remove it from the list", to: "remove", needs: "databases.destroy" }],
    });
    return { level: "bad", text: "couldn't be created", problems };
  }

  // What went wrong last, until something else is done
  // The replica that couldn't be built again says why itself
  const said = last?.kind === "replica-rebuild" && replicas(d).some((r) => r.state === "lost" && r.server === last.params.node);
  if (last?.status === "failed" && last.kind !== "create" && !said) {
    problems.push({
      kind: "warning", title: `${what(last).replace(/\bit\b/, d.name)} failed.`, text: sentence(last.message ?? ""),
      actions: [{ label: "See its log", to: `overview/op-${last.id}` }],
    });
  }
  const cant = apps.length ? `${names(apps)} can't use it until then. ` : "";
  if (d.state === "destroyed") {
    problems.push({
      kind: "warning", title: `Its container is gone, its data is still on ${node}.`,
      text: `Start it to have it back as it was. ${cant}Delete the data to free its room and the name.`,
      actions: [{ ...start, label: "Start it again" }, { label: "Delete the data", to: "settings/destroy", needs: "databases.destroy" }],
    });
    return { level: "off", text: "destroyed, data kept", problems };
  }
  const restored = openRestore(d);
  if (d.state === "stopped") {
    if (restored) problems.push(restored);
    problems.push({ kind: "warning", title: "It's stopped.", text: `Its data stays, and it starts when you say so. ${cant}`.trim(), actions: [start] });
    return { level: "off", text: "stopped", problems };
  }

  const logs: Action = { label: "See the logs", to: "logs" };
  // The one that heard from the primary last takes its place
  const next = replicas(d).filter(promotable).sort((a, b) => (b.streamed_at ?? "").localeCompare(a.streamed_at ?? "") || (a.lag_bytes ?? 0) - (b.lag_bytes ?? 0))[0];
  const promote: Action[] = next ? [{ label: `Promote ${next.server}`, to: `replicas/promote-${next.number}`, needs: "databases.manage" }] : [];
  const s = statusOf(d as DatabaseDetails);
  let bad = "";
  if (s?.container === "unknown") {
    bad = `${node} doesn't answer`;
    problems.unshift({ kind: "error", title: `${bad}.`, text: `It may still run, but Docktrine can't see it. ${sentence(s.error ?? "")}`.trim(), actions: promote });
  } else if (s?.container === "missing") {
    bad = "container gone";
    problems.unshift({ kind: "error", title: "Its container is gone.", text: `Starting it makes the container again, on the data that is still on ${node}. ${cant}`.trim(), actions: [start, ...promote] });
  } else if (s && !s.healthy && s.container !== "running") {
    bad = s.container === "restarting" ? "keeps restarting" : "not running";
    problems.unshift({
      kind: "error", title: s.container === "restarting" ? "PostgreSQL keeps stopping." : "Its container isn't running.",
      text: `Nobody stopped it from here; the logs may say why. ${cant}`.trim(), actions: [start, logs, ...promote],
    });
  } else if (s && !s.healthy) {
    bad = "doesn't answer";
    problems.unshift({ kind: "error", title: "PostgreSQL doesn't answer.", text: sentence(s.error ?? ""), actions: [logs, ...promote] });
  }
  const failed = problems.length > 0;
  // Until something else is done: it isn't about the server
  if (last?.status === "succeeded" && last.kind === "create" && last.message) {
    problems.push({ kind: "error", title: "Some of the restored data is damaged.", text: sentence(last.message.replace(/^Some of the restored data is damaged: /, "")), actions: [{ label: "See its log", to: `overview/op-${last.id}` }] });
  }
  if (restored) problems.push(restored);
  // Its own snapshots matter more than a replica that is behind
  const about = [...fenceProblems(d), ...(d.snapshots ? snapshotProblems(d.snapshots, node) : []), ...(d.monitoring ? measuredProblems(d, d.monitoring, s, node) : []), ...replicaProblems(d, (d.monitoring?.alerts.lag_minutes ?? 5) * 60)].sort((a, b) => Number(b.kind === "error") - Number(a.kind === "error"));
  problems.push(...about.map(({ word: _, ...p }) => p));
  // The worst first, whatever it's about
  problems.sort((a, b) => Number(b.kind === "error") - Number(a.kind === "error"));
  if (bad) return { level: "bad", text: bad, problems };
  if (about[0]?.kind === "error") return { level: "warn", text: about[0].word, problems };
  if (failed) return { level: "warn", text: "last change failed", problems };
  if (restored) return { level: "warn", text: "restore to confirm", problems };
  if (about.length) return { level: "warn", text: about[0].word, problems };
  if (problems.length) return { level: "warn", text: "damaged data", problems };
  return { level: "ok", text: "running", problems };
}

export function linkState(l: DatabaseLink): { level: Level; text: string; note: string } {
  const by = l.by ? ` by ${l.by}` : "";
  switch (l.state) {
    case "pending":
      return { level: "warn", text: "to approve", note: `Asked for${by}: a deploy with it in docktrine.yaml. Until it's approved the app doesn't have the secret` };
    case "approved":
      return { level: "ok", text: "approved", note: "Each preview gets a database of its own when it's deployed, deleted with it" };
    case "linking":
      return { level: "busy", text: "linking", note: "" };
    case "linked":
      return { level: "ok", text: "linked", note: l.old_password_works ? "The password before the last change still works, as the app may not have the new one. Change it again to finish" : "" };
    case "unlinking":
      return { level: "busy", text: "unlinking", note: "" };
    default:
      return l.dbname
        ? { level: "off", text: "unlinked", note: `Its data is still there${l.revoked ? ". Deploys don't link it again until someone does here" : ""}` }
        : { level: "off", text: "refused", note: "Deploys don't link it until someone does here" };
  }
}

// What's wrong first, then by name
const order: Record<Level, number> = { bad: 0, warn: 1, busy: 2, ok: 3, off: 4 };
export const byUrgency = <T extends { d: ManagedDatabase; s: Summary }>(a: T, b: T) =>
  order[a.s.level] - order[b.s.level] || a.d.name.localeCompare(b.d.name);
