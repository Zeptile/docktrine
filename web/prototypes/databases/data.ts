// Made-up databases, one for each situation the screens have to show.
// Field names follow the design's tables where there is one; the real
// types come from the API.

const now = Date.now();
export const ago = (minutes: number) => new Date(now - minutes * 60_000).toISOString();
export const at = (iso: string) => new Date(iso).toLocaleString("en-GB", { day: "numeric", month: "short", hour: "2-digit", minute: "2-digit" });
export const HOUR = 60, DAY = 1440;
const GB = 1024 ** 3, MB = 1024 ** 2;

export type Level = "ok" | "busy" | "warn" | "bad" | "off";
// As the lamps of app.css
export const lamp: Record<Level, string> = {
  ok: "light-live",
  busy: "light-deploying",
  warn: "light-deploying !animate-none",
  bad: "light-failed",
  off: "light-off",
};
export const tone: Record<Level, string> = { ok: "", busy: "text-warning", warn: "text-warning", bad: "text-destructive", off: "text-muted-foreground" };

export interface Problem {
  kind: "error" | "warning";
  title: string;
  text: string;
  // Where it's dealt with: a drawer or tab of this database
  actions?: { label: string; to: string }[];
}
export interface Instance {
  number: number;
  node: string;
  role: "primary" | "replica";
  level: Level;
  state: string;
  // How far behind the primary, for a replica
  lagBytes?: number;
  lagSeconds?: number;
  note?: string;
  reads?: boolean;
}
export interface Link {
  app: string;
  database: string;
  secret: string;
  replicasSecret?: string;
  connections: number;
  level: Level;
  state: string;
  note?: string;
  rotated: string;
}
export interface PgDatabase { name: string; owner: string; size: number; extensions: string[] }
export interface PgUser { name: string; kind: "app" | "person" | "Docktrine"; who: string; may: string; limit?: number; connected: number; rotated?: string }
export interface Target {
  id: "node" | "s3";
  title: string;
  where: string;
  level: Level;
  state: string;
  detail: string;
  keep: number;
  used: number;
  // The range that can be restored to, in days ago, and the holes in it
  from?: number;
  to?: number;
  gaps?: [number, number][];
}
export interface Snapshot { label: string; at: string; type: "full" | "incremental"; why: string; size: number; in: string[]; level: Level; state: string; note?: string }
export interface Op { id: number; what: string; level: Level; state: string; at: string; took: string; by: string; log: string; message?: string }
export interface Setting { name: string; value: string; preset?: string; restart: boolean; about: string }
export interface Running { id: number; title: string; phases: string[]; at: number; since: string; note?: string }
export interface Query { text: string; database: string; calls: number; mean: number; share: number }

export interface Db {
  name: string;
  level: Level;
  state: string;
  version: string;
  memory: string;
  cpus: number;
  size: number;
  diskFree: number;
  fullIn?: number;
  // In bytes a day
  grows?: number;
  connections?: number;
  maxConnections: number;
  created: string;
  problems: Problem[];
  running?: Running;
  upgrade?: string;
  instances: Instance[];
  links: Link[];
  databases: PgDatabase[];
  users: PgUser[];
  targets: Target[];
  snapshots: Snapshot[];
  settings: Setting[];
  ops: Op[];
  queries: Query[];
}

const createLog = `Checking tor-1: 5.2 GiB of memory and 180 GiB of disk free
Pulling postgres:18.7-trixie
Making the volumes and the network docktrine-db.shop-db
Making an empty cluster, with checksums
Starting docktrine-db.shop-db.1
Ready: PostgreSQL 18.7 answers`;

const base = {
  level: "ok" as Level, state: "running", version: "18.7", memory: "2 GB", cpus: 2, size: 0, diskFree: 180 * GB, maxConnections: 100,
  problems: [], instances: [], links: [], databases: [], users: [], targets: [], snapshots: [], settings: [], ops: [], queries: [],
};
const nodeTarget = (node: string, more: Partial<Target> = {}): Target => ({
  id: "node", title: "On the node", where: node, level: "ok", state: "up to date", keep: 7, used: 9.1 * GB, from: 7, to: 0,
  detail: "Full on Sundays, incremental every day at 03:00, changes every minute.", ...more,
});
const s3 = (more: Partial<Target> = {}): Target => ({
  id: "s3", title: "S3", where: "s3.example.com/backups/shop-db", level: "ok", state: "up to date", keep: 30, used: 31.4 * GB, from: 30, to: 0,
  detail: "Full on Sundays, incremental every day at 03:00, changes every minute. Encrypted; you saved the key on 2 December.", ...more,
});
// At 03:00 every day, a full one on Sundays, as the schedule says
const daily = (count: number, size: number, where: string[]): Snapshot[] =>
  Array.from({ length: count }, (_, i) => {
    const at = new Date(now);
    at.setHours(3, 0, 0, 0);
    if (at.getTime() > now) at.setDate(at.getDate() - 1);
    at.setDate(at.getDate() - i);
    const full = at.getDay() === 0;
    return {
      label: `s${i}`, at: at.toISOString(), type: full ? "full" : "incremental", why: "schedule",
      size: full ? size : size * (0.02 + 0.007 * ((i * 5) % 4)), in: i < 7 ? where : where.slice(-1), level: "ok", state: "kept",
    };
  });
const superuser: PgUser = { name: "postgres", kind: "Docktrine", who: "the console and Docktrine itself", may: "everything", connected: 1 };

export const DATABASES: Db[] = [
  {
    ...base,
    name: "shop-db", memory: "4 GB", size: 12.4 * GB, fullIn: 140, grows: 90 * MB, connections: 34, maxConnections: 200, created: ago(92 * DAY),
    instances: [
      { number: 1, node: "tor-1", role: "primary", level: "ok", state: "takes writes" },
      { number: 2, node: "tor-2", role: "replica", level: "ok", state: "streaming", lagBytes: 48 * 1024, lagSeconds: 0.2, reads: true },
      { number: 3, node: "mtl-1", role: "replica", level: "ok", state: "streaming", lagBytes: 310 * 1024, lagSeconds: 0.9, reads: true },
    ],
    links: [
      { app: "shop/production", database: "shop", secret: "DATABASE_URL", replicasSecret: "DATABASE_RO_URL", connections: 22, level: "ok", state: "linked", rotated: ago(41 * DAY) },
      { app: "analytics/production", database: "analytics", secret: "DATABASE_URL", connections: 9, level: "ok", state: "linked", rotated: ago(12 * DAY) },
      { app: "shop/preview", database: "one per preview", secret: "DATABASE_URL", connections: 0, level: "warn", state: "to approve", note: "Asked for by docktrine.yaml, 20 minutes ago", rotated: ago(20) },
    ],
    databases: [
      { name: "shop", owner: "shop", size: 10.9 * GB, extensions: ["pg_trgm", "pgcrypto"] },
      { name: "analytics", owner: "analytics", size: 1.5 * GB, extensions: [] },
    ],
    users: [
      { name: "shop", kind: "app", who: "shop/production", may: "own shop", connected: 22, limit: 60, rotated: ago(41 * DAY) },
      { name: "analytics", kind: "app", who: "analytics/production", may: "own analytics", connected: 9, rotated: ago(12 * DAY) },
      { name: "maria", kind: "person", who: "Maria Lind", may: "read shop", connected: 1, limit: 5, rotated: ago(8 * DAY) },
      superuser,
    ],
    targets: [nodeTarget("tor-1"), s3()],
    snapshots: [
      { label: "m1", at: ago(2 * HOUR), type: "incremental", why: "sam, before a migration", size: 0.2 * GB, in: ["node", "S3"], level: "ok", state: "kept" },
      ...daily(29, 7.8 * GB, ["node", "S3"]),
    ],
    settings: [
      { name: "work_mem", value: "16MB", preset: "10MB", restart: false, about: "Memory for each sort or join before it goes to disk" },
      { name: "max_connections", value: "200", preset: "100", restart: true, about: "How many can be connected at once" },
      { name: "log_min_duration_statement", value: "500ms", preset: "1s", restart: false, about: "Queries slower than this are logged" },
    ],
    ops: [
      { id: 64, what: "Snapshot, before a migration", level: "ok", state: "done", at: ago(2 * HOUR), took: "14s", by: "sam", log: "Incremental snapshot to the node and S3\n212 MiB stored\nDone" },
      { id: 58, what: "Settings changed: work_mem", level: "ok", state: "done", at: ago(3 * DAY), took: "2s", by: "sam", log: "Checked against pg_settings\nApplied without a restart" },
      { id: 51, what: "Replica added on mtl-1", level: "ok", state: "done", at: ago(20 * DAY), took: "6m 12s", by: "maria", log: "Copying 11.8 GiB from tor-1\nStreaming" },
      { id: 47, what: "Upgraded from 18.6 to 18.7", level: "ok", state: "done", at: ago(33 * DAY), took: "48s", by: "sam", log: "Snapshot\nStopped for 9 seconds\nHealthy on 18.7" },
      { id: 1, what: "Created", level: "ok", state: "done", at: ago(92 * DAY), took: "21s", by: "sam", log: createLog },
    ],
    queries: [
      { text: "SELECT p.*, c.name FROM products p JOIN categories c ON c.id = p.category_id WHERE p.title ILIKE $1 ORDER BY p.sold DESC LIMIT $2", database: "shop", calls: 18_420, mean: 184, share: 41 },
      { text: "SELECT date_trunc($1, at), count(*) FROM events WHERE at > $2 GROUP BY 1", database: "analytics", calls: 288, mean: 2130, share: 7 },
      { text: "UPDATE carts SET updated_at = now(), items = $1 WHERE id = $2", database: "shop", calls: 61_200, mean: 3.1, share: 2 },
      { text: "SELECT * FROM orders WHERE customer_id = $1 ORDER BY created_at DESC", database: "shop", calls: 40_811, mean: 1.8, share: 1 },
    ],
  },
  {
    ...base,
    name: "billing-db", level: "warn", state: "S3 snapshots paused", version: "17.8", upgrade: "17.9", size: 38.6 * GB, diskFree: 21 * GB, fullIn: 9, grows: 2.3 * GB, connections: 88, created: ago(200 * DAY),
    problems: [
      { kind: "error", title: "Snapshots to S3 are paused.", text: "s3.example.com hasn't answered for 5 hours and the disk was filling up. The node still keeps its own copy. S3 resumes by itself with a full snapshot; the time between can't be restored from it.", actions: [{ label: "Test the connection", to: "snapshots/s3" }] },
      { kind: "warning", title: "The disk of tor-2 is full in about 9 days.", text: "21 GiB free, and billing-db grows by 2.3 GiB a day.", actions: [{ label: "See the growth", to: "monitoring" }] },
    ],
    instances: [
      { number: 1, node: "tor-2", role: "primary", level: "ok", state: "takes writes" },
      { number: 3, node: "mtl-1", role: "replica", level: "bad", state: "can't catch up", lagBytes: 6.2 * GB, lagSeconds: 5 * 3600, note: "The primary no longer has the changes it needs, and S3 is paused. Build it again, or wait for S3.", reads: false },
    ],
    links: [{ app: "billing/production", database: "billing", secret: "DATABASE_URL", connections: 86, level: "warn", state: "deploy to apply", note: "The new password is used from the next deploy", rotated: ago(30) }],
    databases: [{ name: "billing", owner: "billing", size: 38.5 * GB, extensions: ["btree_gist"] }],
    users: [{ name: "billing", kind: "app", who: "billing/production", may: "own billing", connected: 86, rotated: ago(30) }, superuser],
    targets: [
      nodeTarget("tor-2", { used: 44 * GB }),
      s3({ where: "s3.example.com/backups/billing-db", level: "bad", state: "paused", used: 97 * GB, to: 0.21, gaps: [[13, 11.6]], detail: "No answer since 09:00. Before that: full on Sundays, incremental every day at 03:00." }),
    ],
    snapshots: [
      { label: "f1", at: ago(35), type: "incremental", why: "maria", size: 0, in: ["node"], level: "bad", state: "failed", note: "No room: it needs 24 GiB and tor-2 has 21 GiB free" },
      ...daily(29, 24 * GB, ["node", "S3"]).filter((_, i) => i !== 11 && i !== 12),
    ],
    ops: [
      { id: 31, what: "Upgrade from 17.8 to 17.9", level: "bad", state: "failed, still on 17.8", at: ago(50), took: "2m 40s", by: "maria", message: "17.9 didn't answer within 2 minutes, so 17.8 runs again. Nothing was lost.", log: "Snapshot\nStopped 17.8\nStarted 17.9\nNo answer after 120 seconds\nStopped 17.9, started 17.8\nHealthy on 17.8" },
      { id: 30, what: "Password rotated for billing/production", level: "ok", state: "done", at: ago(60), took: "1s", by: "maria", log: "billing_b has a new password\nSecret DATABASE_URL changed" },
    ],
    queries: [{ text: "SELECT sum(amount) FROM invoice_lines WHERE invoice_id = ANY($1)", database: "billing", calls: 9120, mean: 420, share: 63 }],
  },
  {
    ...base,
    name: "events-db", level: "bad", state: "primary lost", size: 5.1 * GB, created: ago(60 * DAY),
    problems: [{ kind: "error", title: "Its primary is lost: tor-2 hasn't answered for 12 minutes.", text: "Apps can't write to it. If tor-2 won't be back soon, promote the replica on mtl-1.", actions: [{ label: "Promote mtl-1", to: "replicas/promote-2" }] }],
    instances: [
      { number: 1, node: "tor-2", role: "primary", level: "bad", state: "no answer", note: "Last seen 12 minutes ago" },
      { number: 2, node: "mtl-1", role: "replica", level: "warn", state: "has no primary", lagBytes: 1.3 * MB, lagSeconds: 4, note: "4 seconds behind when last measured", reads: true },
    ],
    links: [{ app: "events/production", database: "events", secret: "DATABASE_URL", connections: 0, level: "bad", state: "can't write", rotated: ago(60 * DAY) }],
    databases: [{ name: "events", owner: "events", size: 5 * GB, extensions: ["pg_partman"] }],
    users: [{ name: "events", kind: "app", who: "events/production", may: "own events", connected: 0, rotated: ago(60 * DAY) }, superuser],
    targets: [nodeTarget("tor-2", { level: "bad", state: "no answer", to: 0.01 }), s3({ where: "s3.example.com/backups/events-db", used: 12 * GB, to: 0.01 })],
    snapshots: daily(29, 3.2 * GB, ["node", "S3"]),
    ops: [{ id: 12, what: "Replica added on mtl-1", level: "ok", state: "done", at: ago(30 * DAY), took: "2m 2s", by: "sam", log: "Copying 4.1 GiB from tor-2\nStreaming" }],
  },
  {
    ...base,
    name: "queue-db", level: "bad", state: "old primary not stopped", size: 1.1 * GB, connections: 12, fullIn: 400, grows: 6 * MB, created: ago(80 * DAY),
    problems: [{ kind: "error", title: "The old primary on tor-2 isn't confirmed stopped.", text: "mtl-1 was promoted by force 6 minutes ago, and queue-db.internal goes there. tor-2 is stopped the moment it answers. Until then queue/worker, which runs on tor-2 itself, may still write to the old one.", actions: [{ label: "See both", to: "replicas" }] }],
    instances: [
      { number: 2, node: "mtl-1", role: "primary", level: "ok", state: "takes writes", note: "Promoted 6 minutes ago" },
      { number: 1, node: "tor-2", role: "replica", level: "bad", state: "not confirmed stopped", note: "The old primary. Its data is kept for 7 days once it's back, as it may have writes nobody else has", reads: false },
    ],
    links: [{ app: "queue/worker", database: "queue", secret: "DATABASE_URL", connections: 12, level: "ok", state: "linked", rotated: ago(80 * DAY) }],
    databases: [{ name: "queue", owner: "queue", size: 1 * GB, extensions: [] }],
    users: [{ name: "queue", kind: "app", who: "queue/worker", may: "own queue", connected: 12, rotated: ago(80 * DAY) }, superuser],
    targets: [nodeTarget("mtl-1", { from: 0.003, used: 0.7 * GB }), s3({ where: "s3.example.com/backups/queue-db", used: 3 * GB })],
    snapshots: daily(29, 0.7 * GB, ["S3"]),
    ops: [{ id: 22, what: "Promoted mtl-1 by force", level: "warn", state: "waiting for tor-2", at: ago(6), took: "8s", by: "sam", log: "tor-2 doesn't answer: the old primary can't be confirmed stopped\nForced by sam\nPromoted mtl-1\nqueue-db.internal goes to mtl-1\nWaiting for tor-2" }],
  },
  {
    ...base,
    name: "wiki-db", level: "warn", state: "restore to confirm", memory: "1 GB", size: 0.8 * GB, connections: 5, fullIn: 900, grows: 2 * MB, created: ago(150 * DAY),
    problems: [{ kind: "warning", title: `Restored to ${at(ago(142))}. Is everything there?`, text: "The data from before the restore is kept for 7 days, so you can still go back. Going back loses what was written since.", actions: [{ label: "Keep the restored data", to: "snapshots/confirm" }, { label: "Go back", to: "snapshots/undo" }] }],
    instances: [{ number: 2, node: "tor-1", role: "primary", level: "ok", state: "takes writes" }],
    links: [{ app: "wiki/production", database: "wiki", secret: "DATABASE_URL", connections: 5, level: "ok", state: "linked", rotated: ago(150 * DAY) }],
    databases: [{ name: "wiki", owner: "wiki", size: 0.8 * GB, extensions: ["unaccent"] }],
    users: [{ name: "wiki", kind: "app", who: "wiki/production", may: "own wiki", connected: 5, rotated: ago(150 * DAY) }, superuser],
    targets: [nodeTarget("tor-1", { used: 1.4 * GB })],
    snapshots: [{ label: "r1", at: ago(50), type: "incremental", why: "before the restore", size: 0.01 * GB, in: ["node"], level: "ok", state: "kept" }, ...daily(6, 0.5 * GB, ["node"])],
    ops: [{ id: 19, what: `Restored to ${at(ago(142))}`, level: "ok", state: "done", at: ago(48), took: "1m 5s", by: "maria", log: "Snapshot first\nRestored into a new instance\nStopped at the moment asked for\npg_amcheck found nothing wrong\nwiki-db.internal goes to the new instance" }],
  },
  {
    ...base,
    name: "notes-db", memory: "512 MB", cpus: 1, size: 8 * MB, connections: 1, maxConnections: 50, created: ago(3),
    instances: [{ number: 1, node: "tor-2", role: "primary", level: "ok", state: "takes writes" }],
    users: [{ ...superuser }],
    databases: [],
    targets: [nodeTarget("tor-2", { from: undefined, to: undefined, used: 0, state: "first one tonight", level: "ok" })],
    ops: [{ id: 71, what: "Created", level: "ok", state: "done", at: ago(3), took: "19s", by: "sam", log: createLog.replaceAll("shop-db", "notes-db").replaceAll("tor-1", "tor-2") }],
  },
  {
    ...base,
    name: "status-db", level: "busy", state: "being created", memory: "1 GB", size: 0, created: ago(0.3), diskFree: 0,
    running: { id: 72, title: "Creating status-db", phases: ["Check the node", "Get PostgreSQL 18.7", "Make its volumes", "Make an empty cluster", "Start it"], at: 1, since: ago(0.3), note: "Downloading postgres:18.7-trixie, 62 of 154 MB" },
    instances: [{ number: 1, node: "mtl-1", role: "primary", level: "busy", state: "being created" }],
    ops: [{ id: 72, what: "Creating", level: "busy", state: "running", at: ago(0.3), took: "18s so far", by: "sam", log: "Checking mtl-1: 9.8 GiB of memory and 410 GiB of disk free\nPulling postgres:18.7-trixie" }],
  },
  {
    ...base,
    name: "crm-db", level: "bad", state: "couldn't be created", size: 0, created: ago(26), diskFree: 0,
    problems: [{ kind: "error", title: "It couldn't be created.", text: "mtl-1 stopped answering while PostgreSQL was downloading. Everything made so far was removed, and nothing was lost.", actions: [{ label: "Try again", to: "new" }] }],
    ops: [{ id: 70, what: "Creating", level: "bad", state: "failed", at: ago(26), took: "1m 3s", by: "maria", message: "mtl-1 stopped answering", log: "Checking mtl-1\nPulling postgres:18.7-trixie\nmtl-1 stopped answering\nRemoved the volumes and the network" }],
  },
  {
    ...base,
    name: "old-blog-db", level: "off", state: "destroyed, data kept", version: "16.12", memory: "512 MB", cpus: 1, size: 0.4 * GB, created: ago(400 * DAY),
    problems: [{ kind: "warning", title: "Its container is gone, its data is still on tor-1.", text: "Start it to have it back as it was. Delete the data to free 410 MiB and the name.", actions: [{ label: "Start it again", to: "start" }, { label: "Delete the data", to: "settings/destroy" }] }],
    instances: [{ number: 1, node: "tor-1", role: "primary", level: "off", state: "destroyed" }],
    ops: [{ id: 66, what: "Destroyed, data kept", level: "ok", state: "done", at: ago(2 * DAY), took: "4s", by: "sam", log: "Stopped\nRemoved the container and the network\nKept docktrine-db.old-blog-db.1" }],
  },
];

export const find = (name: string) => DATABASES.find((d) => d.name === name);
export const primary = (d: Db) => d.instances.find((i) => i.role === "primary");
export const replicas = (d: Db) => d.instances.filter((i) => i.role === "replica");
export const usable = (d: Db) => !["being created", "couldn't be created", "destroyed, data kept"].includes(d.state);
export const latest = (d: Db) => d.snapshots.find((s) => s.level === "ok");

// A line over time that looks measured: a level, a drift, a daily wave, noise
export function series(days: number, start: number, end: number, wave = 0, noise = 0, points = 96) {
  return Array.from({ length: points }, (_, i) => {
    const t = i / (points - 1);
    const daily = Math.sin((t * days - 0.35) * Math.PI * 2) * wave;
    const jitter = (Math.sin(i * 12.9898) * 43758.5453) % 1;
    return { at: ago((1 - t) * days * DAY), value: Math.max(0, start + (end - start) * t + daily + jitter * noise) };
  });
}

export const LOGS = `2026-12-23 13:58:02.114 UTC [1] LOG:  starting PostgreSQL 18.7 (Debian 18.7-1.pgdg13+1)
2026-12-23 13:58:02.115 UTC [1] LOG:  listening on IPv4 address "0.0.0.0", port 5432
2026-12-23 13:58:02.131 UTC [31] LOG:  database system was shut down at 2026-12-23 13:58:01 UTC
2026-12-23 13:58:02.140 UTC [1] LOG:  database system is ready to accept connections
2026-12-23 14:02:41.006 UTC [212] shop@shop LOG:  duration: 612.402 ms  statement: SELECT p.*, c.name FROM products p …
2026-12-23 14:03:02.144 UTC [29] LOG:  checkpoint starting: time
2026-12-23 14:03:17.518 UTC [29] LOG:  checkpoint complete: wrote 1022 buffers (0.8%)`;
