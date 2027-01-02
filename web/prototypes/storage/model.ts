// What the storage pages show. Close to the tables in
// docs/roadmap/blob-storage-details.md, so the API's types can start here.
import type { Level } from "$lib/components/ui/state";

export type Kind = "local" | "node" | "s3" | "cluster";
export type Use = "self" | "streams" | "backups" | "images" | "databases";

export interface Destination {
  name: string;
  kind: Kind;
  // Whose disk it is
  node?: string;
  path?: string;
  address?: string;
  bucket?: string;
  prefix?: string;
  region?: string;
  state: "ok" | "checking" | "failing" | "removing";
  message?: string;
  checked_at: string;
  // What it was seen to do, by trying it
  provides: { links: boolean; once: boolean; versions: boolean; lock: boolean };
  bytes: number;
  // Of a disk or the cluster; outside S3 doesn't say
  total?: number;
  // Objects the database doesn't name
  unknown?: { bytes: number; objects: number };
}

// own: the app's own node, which isn't a destination
export const OWN = "own";

export interface Copy { place: string; state: "ok" | "running" | "failed"; bytes?: number; message?: string }
export interface Backup { id: number; at: string; why: string; copies: Copy[] }

export interface AppData {
  app: string;
  env: string;
  node: string;
  // Its node doesn't answer, or the environment was destroyed
  away?: boolean;
  destroyed?: boolean;
  // Where new backups go
  places: string[];
  daily?: string;
  backups: Backup[];
  sqlite?: Sqlite;
}

export type StreamState = "first" | "ok" | "behind" | "filling" | "failing";
export interface SqliteFile { path: string; bytes: number; state: StreamState; sent_at?: string; waiting?: number; message?: string }
export interface Sqlite {
  files: SqliteFile[];
  destination: string;
  when_lost: "wait" | "move";
  keep_days: number;
  from: string;
  // Other files in the volume, which no stream has
  uncovered?: { paths: string[]; bytes: number };
  // Its node is silent: what happens next
  lost?: { state: "waiting" | "held"; text: string };
}
export interface Kept {
  app: string;
  env: string;
  node: string;
  why: "moved" | "lost" | "restored";
  state: "pending" | "kept";
  cut_at: string;
  until?: string;
  bytes: number;
  // Written after the cut, in no stream
  after?: number;
}

export interface SelfTest { at: string; ok: boolean; took: string; restored_to: string; message?: string }
export interface Self {
  destination: string;
  sent_at: string;
  waiting?: string;
  from: string;
  keep_days: number;
  tests: SelfTest[];
  kit?: { made_at: string; by: string; changed: string[] };
}
export interface Takeover {
  at: number;
  since: string;
  nodes: { node: string; state: "old" | "offered" | "trying" | "new" | "done"; note?: string }[];
  differs: { app: string; env: string; node: string; what: string; kind: "missing" | "unknown" | "version" }[];
}

export interface ClusterNode {
  node: string;
  site: string;
  state: "preparing" | "joining" | "active" | "away" | "draining" | "empty";
  since?: string;
  used: number;
  limit: number;
  path: string;
  link: "direct" | "gateway";
  snapshot_at?: string;
  note?: string;
}
export interface Cluster {
  version: string;
  next?: string;
  nodes: ClusterNode[];
  used: number;
  usable: number;
  full_in?: number;
  risk?: { bytes: number; text: string };
  repaired_at: string;
  outside?: { to: string; behind: string; level: Level; waiting: number; days: number; hold?: { bucket: string; gone: number; of: number } };
}

export interface File { name: string; bytes: number; at: string; type: string }
export interface Key { name: string; rights: "read" | "write"; app?: string; secrets?: string; access: string; used_at?: string }
export interface Bucket {
  name: string;
  destination: string;
  files: File[];
  // More than the listed ones
  count: number;
  bytes: number;
  limit?: number;
  expire_days?: number;
  host?: string;
  keys: Key[];
}

export interface Install {
  // Seen, not changed
  readonly?: boolean;
  nodes: string[];
  away: string[];
  destinations: Destination[];
  // Backups go to several, the others to one. None: as today
  uses: Partial<Record<Use, string[]>>;
  apps: AppData[];
  kept: Kept[];
  self?: Self;
  takeover?: Takeover;
  shut?: { at: string; from: string };
  cluster?: Cluster;
  buckets: Bucket[];
}

// A file on its way from the browser
export interface Upload { id: number; name: string; bytes: number; sent: number; state: "sending" | "done" | "failed"; message?: string }
