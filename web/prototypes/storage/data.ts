// Made-up installs, one for each situation a page has to cope with.
import { OWN, type AppData, type Backup, type Bucket, type Cluster, type Copy, type Destination, type File, type Install } from "./model";

const GiB = 1024 ** 3, MiB = 1024 ** 2;
const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const HOUR = 60, DAY = 1440;

export const INSTALLS = [
  { id: "trouble", label: "Five nodes, some trouble" },
  { id: "fine", label: "Five nodes, all fine" },
  { id: "new", label: "One machine, nothing set up" },
  { id: "one", label: "One machine with outside S3" },
  { id: "nodes", label: "Four nodes, no cluster yet" },
  { id: "rebuilt", label: "Gateway just rebuilt" },
  { id: "shut", label: "Old gateway, shut out" },
  { id: "viewer", label: "Someone who can only look" },
  { id: "long", label: "Very long names" },
  { id: "error", label: "The API fails" },
  { id: "loading", label: "Still loading" },
] as const;
export type InstallId = (typeof INSTALLS)[number]["id"];

let id = 400;
const all = (places: string[], bytes: number): Copy[] => places.map((place) => ({ place, state: "ok", bytes }));
const daily = (places: string[], bytes: number, first = 5 * HOUR): Backup[] => [
  ...[0, 1, 2, 3, 4].map((d) => ({ id: id--, at: ago(first + d * DAY), why: "daily", copies: all(places, bytes * (1 - d / 100)) })),
  { id: id--, at: ago(first + 5 * DAY + 90), why: "before deployment #212", copies: all(places, bytes * 0.94) },
];

const offsite = (): Destination => ({ name: "offsite", kind: "s3", address: "https://s3.example.com", bucket: "acme-docktrine", prefix: "main", region: "ca-east", state: "ok", checked_at: ago(4), provides: { links: true, once: true, versions: true, lock: false }, bytes: 318 * GiB });
const disk = (bytes = 41 * GiB): Destination => ({ name: "gateway", kind: "local", path: "/var/lib/docktrine/storage", state: "ok", checked_at: ago(2), provides: { links: false, once: true, versions: false, lock: false }, bytes, total: 160 * GiB });

const PHOTOS: File[] = [
  ...["harbour", "market-hall", "tram-depot", "old-mill"].map((n, i) => ({ name: `2026/12/${n}.jpg`, bytes: (3.1 + i) * MiB, at: ago((i + 2) * DAY), type: "image/jpeg" })),
  ...["first-snow", "skating-rink"].map((n, i) => ({ name: `2027/01/${n}.jpg`, bytes: (4.4 + i) * MiB, at: ago(300 + i * 40), type: "image/jpeg" })),
  { name: "exports/albums-2026.zip", bytes: 6.2 * GiB, at: ago(3 * DAY), type: "application/zip" },
  { name: "index.html", bytes: 4200, at: ago(9 * DAY), type: "text/html" },
  { name: "robots.txt", bytes: 64, at: ago(40 * DAY), type: "text/plain" },
];
const buckets = (place: string): Bucket[] => [
  { name: "photos", destination: place, files: PHOTOS, count: 48_210, bytes: 131 * GiB, limit: 200 * GiB, host: "photos.example.com", keys: [
    { name: "photos/production", app: "photos/production", secrets: "PHOTOS", rights: "write", access: "GK7a31f09c", used_at: ago(1) },
    { name: "laptop-sync", rights: "read", access: "GK20be77d1", used_at: ago(6 * DAY) },
  ] },
  { name: "invoices", destination: place, files: [1, 2, 3, 4].map((n) => ({ name: `2026/invoice-${1040 + n}.pdf`, bytes: 88_000 + n * 900, at: ago(n * 2 * DAY), type: "application/pdf" })), count: 1_904, bytes: 212 * MiB, keys: [{ name: "billing/production", app: "billing/production", secrets: "INVOICES", rights: "write", access: "GK93cc1a40", used_at: ago(70) }] },
  { name: "exports", destination: place, files: [], count: 0, bytes: 0, limit: 10 * GiB, expire_days: 14, keys: [] },
];

const cluster = (): Cluster => ({
  version: "2.1.0", used: 171 * GiB, usable: 300 * GiB, full_in: 96, repaired_at: ago(3 * DAY),
  nodes: [
    { node: "tor-1", site: "Toronto", state: "active", used: 128 * GiB, limit: 250 * GiB, path: "/srv/store", link: "direct", snapshot_at: ago(2 * HOUR) },
    { node: "tor-2", site: "Toronto", state: "active", used: 131 * GiB, limit: 250 * GiB, path: "/srv/store", link: "direct", snapshot_at: ago(3 * HOUR) },
    { node: "mtl-1", site: "Montréal", state: "active", used: 171 * GiB, limit: 300 * GiB, path: "/mnt/disk1/store", link: "gateway", snapshot_at: ago(HOUR) },
    { node: "hel-1", site: "Helsinki", state: "active", used: 83 * GiB, limit: 300 * GiB, path: "/srv/store", link: "direct", snapshot_at: ago(4 * HOUR) },
  ],
  outside: { to: "offsite", behind: "2 minutes", level: "ok", waiting: 0, days: 30 },
});

function fine(): Install {
  const both = [OWN, "offsite"];
  const app = (app: string, node: string, bytes: number, more: Partial<AppData> = {}): AppData => ({ app, env: "production", node, places: both, daily: "03:00", backups: daily(more.places ?? both, bytes), ...more });
  const sqlite = (path: string, bytes: number, when_lost: "wait" | "move" = "wait") => ({ files: [{ path, bytes, state: "ok" as const, sent_at: ago(0.05) }], destination: "offsite", when_lost, keep_days: 14, from: ago(14 * DAY) });
  return {
    nodes: ["gateway", "tor-1", "tor-2", "mtl-1", "hel-1"], away: [],
    destinations: [
      { name: "cluster", kind: "cluster", state: "ok", checked_at: ago(1), provides: { links: true, once: false, versions: false, lock: false }, bytes: 171 * GiB, total: 300 * GiB },
      offsite(), disk(),
      { name: "attic", kind: "node", node: "hel-1", path: "/srv/docktrine-backups", state: "ok", checked_at: ago(3), provides: { links: false, once: true, versions: false, lock: false }, bytes: 22 * GiB, total: 500 * GiB },
    ],
    uses: { self: ["offsite"], streams: ["offsite"], backups: both, images: ["gateway"], databases: ["cluster"] },
    apps: [
      app("notes", "tor-1", 340 * MiB, { sqlite: sqlite("/data/notes.db", 212 * MiB, "move") }),
      app("shop", "tor-2", 1.8 * GiB),
      app("wiki", "tor-1", 620 * MiB, { places: [OWN, "attic"] }),
      app("analytics", "hel-1", 4.1 * GiB, { sqlite: sqlite("/var/lib/analytics/events.db", 3.9 * GiB, "move") }),
      app("photos", "mtl-1", 96 * MiB, { sqlite: { ...sqlite("/app/data/library.db", 71 * MiB), files: [{ path: "/app/data/library.db", bytes: 71 * MiB, state: "ok", sent_at: ago(0.05) }, { path: "/app/data/jobs.db", bytes: 2 * MiB, state: "ok", sent_at: ago(0.1) }] } }),
      app("billing", "mtl-1", 54 * MiB),
      { app: "blog", env: "production", node: "tor-2", destroyed: true, places: [], backups: [{ id: 31, at: ago(44 * DAY), why: "before it was destroyed", copies: all(["offsite"], 88 * MiB) }] },
    ],
    kept: [],
    self: {
      destination: "offsite", sent_at: ago(0.05), from: ago(30 * DAY), keep_days: 30,
      tests: [0, 1, 2, 3].map((d) => ({ at: ago(5 * HOUR + d * DAY), ok: true, took: "14s", restored_to: ago(5 * HOUR + d * DAY) })),
      kit: { made_at: ago(19 * DAY), by: "sam", changed: [] },
    },
    cluster: cluster(), buckets: buckets("cluster"),
  };
}

function trouble(): Install {
  const i = fine();
  const app = (name: string) => i.apps.find((a) => a.app === name)!;
  i.away = ["hel-1"];
  Object.assign(i.destinations.find((d) => d.name === "attic")!, { state: "failing", message: "hel-1 doesn't answer", checked_at: ago(6) });
  i.destinations.find((d) => d.name === "offsite")!.unknown = { bytes: 2.3 * GiB, objects: 41 };
  app("notes").sqlite!.uncovered = { paths: ["/data/uploads", "/data/avatars"], bytes: 128 * MiB };
  Object.assign(app("wiki"), { places: [OWN], backups: daily([OWN], 620 * MiB) });
  Object.assign(app("analytics"), { away: true });
  app("analytics").sqlite!.lost = { state: "waiting", text: "hel-1 has been silent for 6 minutes. analytics moves to another node in 2 minutes, unless it's back by then." };
  app("analytics").sqlite!.files[0] = { path: "/var/lib/analytics/events.db", bytes: 3.9 * GiB, state: "behind", sent_at: ago(6), message: "Its node doesn't answer" };
  app("photos").sqlite!.files[0] = { path: "/app/data/library.db", bytes: 71 * MiB, state: "filling", sent_at: ago(190), waiting: 5.1 * GiB, message: "offsite answers slowly: at this speed the disk of mtl-1 is full in 9 hours" };
  app("billing").backups.unshift({ id: 401, at: ago(3 * HOUR), why: "by sam", copies: [{ place: OWN, state: "ok", bytes: 54 * MiB }, { place: "offsite", state: "failed", message: "The connection broke after 31 MiB" }] });
  app("shop").backups.unshift({ id: 402, at: ago(2), why: "before deployment #230", copies: [{ place: OWN, state: "ok", bytes: 1.8 * GiB }, { place: "offsite", state: "running" }] });
  i.kept = [
    { app: "notes", env: "production", node: "mtl-1", why: "lost", state: "kept", cut_at: ago(2 * DAY), until: new Date(Date.now() + 5 * DAY * 60_000).toISOString(), bytes: 210 * MiB, after: 1.2 * MiB },
    { app: "photos", env: "production", node: "tor-2", why: "moved", state: "kept", cut_at: ago(4 * DAY), until: new Date(Date.now() + 3 * DAY * 60_000).toISOString(), bytes: 70 * MiB },
  ];
  i.self!.kit!.changed = ["The key of offsite", "A storage key"];
  const c = i.cluster!;
  Object.assign(c.nodes[3], { state: "away", since: ago(6), note: "Writes go on through the other three" });
  c.next = "2.2.0";
  c.risk = { bytes: 83 * GiB, text: "has two copies in place of three, as hel-1 is away. Losing one more node loses nothing; losing two could." };
  c.outside = { ...c.outside!, behind: "3 hours", level: "warn", waiting: 9 * GiB, hold: { bucket: "photos", gone: 9_120, of: 48_210 } };
  return i;
}

function one(): Install {
  const i = fine();
  return {
    ...i, nodes: ["gateway"], destinations: [{ ...offsite(), bytes: 9.4 * GiB }, disk(7 * GiB)], cluster: undefined, buckets: [],
    uses: { self: ["offsite"], streams: ["offsite"], backups: [OWN, "offsite"], images: ["gateway"], databases: ["offsite"] },
    apps: i.apps.slice(0, 2).map((a) => ({ ...a, node: "gateway", sqlite: a.sqlite && { ...a.sqlite, when_lost: "wait" } })),
  };
}

// A cluster can be made, two nodes keep each other's backups, and an app that should move can't
function nodes(): Install {
  const i = fine();
  const node = (name: string, on: string): Destination => ({ name, kind: "node", node: on, path: "/srv/docktrine-backups", state: "ok", checked_at: ago(3), provides: { links: false, once: true, versions: false, lock: false }, bytes: 12 * GiB, total: 400 * GiB });
  const apps = i.apps.slice(0, 3).map((a, n): AppData => ({ ...a, places: [OWN, n === 1 ? "on-tor-1" : "on-tor-2"], backups: daily([OWN, n === 1 ? "on-tor-1" : "on-tor-2"], 400 * MiB), sqlite: a.sqlite && { ...a.sqlite, destination: "on-tor-2" } }));
  Object.assign(apps[0], { node: "mtl-1", away: true });
  Object.assign(apps[0].sqlite!, { lost: { state: "held", text: "No other node has room for its data twice. It's tried again every minute." }, files: [{ ...apps[0].sqlite!.files[0], state: "behind", sent_at: ago(21), message: "Its node doesn't answer" }] });
  return { ...i, nodes: ["gateway", "tor-1", "tor-2", "mtl-1", "hel-1"], away: ["mtl-1"], destinations: [node("on-tor-1", "tor-1"), node("on-tor-2", "tor-2"), disk()], uses: { backups: [OWN, "on-tor-2"], self: ["on-tor-1"], streams: ["on-tor-2"], images: ["gateway"] }, apps, cluster: undefined, buckets: [], self: { ...i.self!, destination: "on-tor-1", sent_at: ago(2 * DAY), tests: [{ at: ago(300), ok: false, took: "6s", restored_to: ago(300), message: "The newest changes are missing: the copy ends 2 days ago" }, ...i.self!.tests.slice(1)], waiting: "2 days" } };
}

const fresh = (): Install => ({
  nodes: ["gateway"], away: [], destinations: [disk(3 * GiB)], uses: { backups: [OWN], images: ["gateway"] }, kept: [], buckets: [],
  apps: one().apps.map((a) => ({ ...a, sqlite: undefined, daily: undefined, places: [OWN], backups: daily([OWN], 300 * MiB).slice(4) })),
});

function rebuilt(): Install {
  const i = fine();
  i.self = { ...i.self!, sent_at: ago(0.1), tests: [], kit: { made_at: ago(19 * DAY), by: "sam", changed: ["The gateway's network key", "The gateway's SSH key"] } };
  i.takeover = {
    at: 3, since: ago(11),
    nodes: [
      { node: "tor-1", state: "done" }, { node: "tor-2", state: "done" }, { node: "mtl-1", state: "trying", note: "Goes back by itself if it can't reach the new one" },
      { node: "hel-1", state: "old", note: "Didn't answer since the rebuild. Still takes orders from the old gateway" },
    ],
    differs: [
      { app: "shop", env: "production", node: "tor-2", kind: "version", what: "Runs #231, the database knows #230 as the newest" },
      { app: "wiki", env: "preview-88", node: "tor-1", kind: "unknown", what: "Runs there, and the database doesn't know it" },
      { app: "status-page", env: "production", node: "old-gateway", kind: "missing", what: "Ran on the old gateway's machine. Its newest backup in offsite is from 03:00" },
    ],
  };
  i.apps.push({ app: "status-page", env: "production", node: "old-gateway", away: true, places: ["offsite"], daily: "03:00", backups: daily(["offsite"], 31 * MiB) });
  return i;
}

const long = (i: Install): Install => JSON.parse(JSON.stringify(i)
  .replaceAll("tor-1", "production-eu-central-1a.compute.internal.example.com").replaceAll("mtl-1", "production-ca-central-1b.compute.internal.example.com")
  .replaceAll("billing", "customer-billing-and-invoicing-service").replaceAll("notes", "internal-knowledge-base-and-runbooks").replaceAll("offsite", "encrypted-offsite-backups-canada-east")
  .replaceAll("photos", "customer-uploaded-original-photographs").replaceAll("first-snow.jpg", "a-very-long-file-name-that-somebodys-camera-and-phone-made-up-together-20270101-093000.jpg"));

export function install(which: InstallId): Install {
  switch (which) {
    case "trouble": return trouble();
    case "viewer": return { ...trouble(), readonly: true };
    case "long": return long(trouble());
    case "new": return fresh();
    case "one": return one();
    case "nodes": return nodes();
    case "rebuilt": return rebuilt();
    case "shut": return { ...fine(), readonly: true, shut: { at: ago(47), from: "198.51.100.7" } };
    default: return fine();
  }
}
