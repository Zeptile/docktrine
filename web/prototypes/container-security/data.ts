// A made-up install, with a node and an app for each situation. The shapes
// are the API's (GET /nodes/:name/checks, container-checks and minimum, and
// /apps/:app/:env/security and quarantine), where the screens need no more.
import type { NodePortsReport, SecurityProfile } from "$lib/api";

const ago = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const H = 60;
const D = 24 * H;

export type Profile = "docker" | "default" | "strict";

// ---- Checks of a machine

export interface MachineCheck { id: string; status: "ok" | "warning" | "failed" | "unknown"; title: string; detail?: string; fix?: string }

export interface Runs {
  status: "looser" | "foreign" | "unknown";
  name: string;
  image: string;
  app?: string;
  service?: string;
  more: string[];
  reaches: string[];
  // It gained a way to the node
  critical?: boolean;
  note?: string;
  accepted?: { reason: string; by: string; at: string };
}

export interface Machine {
  // Empty: the gateway, which isn't a node here
  name: string;
  at: string;
  error?: string;
  checks: MachineCheck[];
  // Nodes only
  minimum: Profile;
  closed: boolean;
  isolated: boolean;
  // Its agent closes the ports
  agent: boolean;
  running: number;
  containers: Runs[];
  report?: NodePortsReport;
}

const LIST = "2026-12-25";
const known = `Known on ${LIST}.`;
type Over = Record<string, Partial<MachineCheck>>;

// Every check of a node that has it all, but for what's named
function checks(over: Over = {}): MachineCheck[] {
  const fine: MachineCheck[] = [
    { id: "docker", status: "ok", title: "Docker 29.10.0 has the fixes for known ways out of a container", detail: known },
    { id: "runc", status: "ok", title: "runc 1.4.1 has the fixes for known ways out of a container", detail: known },
    { id: "docker-api", status: "ok", title: "Docker's API isn't open to the network" },
    { id: "seccomp", status: "ok", title: "Containers have Docker's seccomp filter" },
    { id: "lsm", status: "ok", title: "AppArmor holds containers", detail: "With the profile docker-default." },
    { id: "kernel", status: "ok", title: "The kernel is from 2026-12-09", detail: "The node runs 6.8.0-94-generic. Whether its distribution has a newer one isn't looked up." },
    { id: "reboot", status: "ok", title: "No kernel update waits for a reboot" },
    { id: "ingress", status: "ok", title: "The ingress reads Docker through a filter" },
    { id: "host-ports", status: "ok", title: "The node's own ports are closed to containers", detail: "But for what apps declare." },
    { id: "minimum", status: "ok", title: "Deploys below the default profile need host access" },
  ];
  return fine.map((c) => ({ ...c, ...over[c.id] }));
}

const openPorts: Partial<MachineCheck> = { status: "warning", title: "Containers reach the node's own ports", detail: "What listens on the node itself, unless its firewall refuses it." };
const noMinimum: Partial<MachineCheck> = { status: "warning", title: "The node has no minimum security profile", detail: "Everyone who deploys to it may give a container all that Docker gives by default." };
const reboot: Partial<MachineCheck> = { status: "warning", title: "A kernel update waits for a reboot", detail: "The node runs 6.8.0-90-generic, and has 6.8.0-94-generic installed.", fix: "Restart the node." };

const why = "ssh: connect to host mtl-1: connection timed out";
const lost = (c: MachineCheck): MachineCheck => {
  const title: Record<string, string> = {
    docker: "Docker's version isn't known", runc: "runc's version isn't known", "docker-api": "Whether Docker's API is open isn't known",
    seccomp: "Whether containers have a seccomp filter isn't known", lsm: "Whether AppArmor or SELinux holds containers isn't known",
    kernel: "The kernel's version isn't known", reboot: "Whether an update waits for a reboot isn't known", ingress: "How the ingress reaches Docker isn't known",
    "host-ports": "Whether the node's own ports are closed isn't known", minimum: "What runs below the node's minimum isn't known",
  };
  return { id: c.id, status: "unknown", title: title[c.id] };
};

const report: NodePortsReport = {
  node: "tor-1", closed: false, seconds: 10, left_out: [], warnings: [],
  connections: [
    { environment: { app: "metrics", environment: "production" }, containers: ["metrics-production-1"], own: false, protocol: "tcp", port: 9100, addresses: ["172.17.0.1"], refused: false },
    { environment: { app: "photos", environment: "production" }, containers: ["photos-production-2"], own: false, protocol: "tcp", port: 5432, addresses: ["10.90.0.2"], published_by: "old-postgres", refused: false },
    { containers: ["portainer_agent"], own: false, protocol: "tcp", port: 53, addresses: ["127.0.0.53"], refused: false, open: "resolver" },
  ],
  manifest: [{ environment: { app: "metrics", environment: "production" }, yaml: "environments:\n  production:\n    host_ports: [9100/tcp]" }],
  host_network: ["node-exporter"],
};

export const MACHINES: Machine[] = [
  {
    name: "tor-1", at: ago(24), minimum: "docker", closed: false, isolated: true, agent: true, running: 17, report,
    checks: checks({ reboot, "host-ports": openPorts, minimum: noMinimum }),
    containers: [
      { status: "looser", name: "billing-production-7", image: "registry.example.com/billing:4.2.0", app: "billing/production", critical: true, more: ["is privileged", "can write to the node's /etc"], reaches: ["is privileged", "can write to the node's /etc"] },
      { status: "looser", name: "photos-production-2", image: "ghcr.io/example/photos:3.1", app: "photos/production", more: ["has no limit on processes"], reaches: [] },
      { status: "foreign", name: "portainer_agent", image: "portainer/agent:2.27.1", more: [], reaches: ["has the node's Docker socket", "can write to the node's /var/lib/docker/volumes"] },
      { status: "foreign", name: "node-exporter", image: "quay.io/prometheus/node-exporter:v1.9.0", more: [], reaches: ["is on the node's own network", "sees the node's processes"], accepted: { reason: "Metrics of the node for Grafana", by: "sam", at: ago(3 * D) } },
      { status: "unknown", name: "analytics-production-web-1", image: "ghcr.io/example/analytics:2.4", app: "analytics/production", service: "web", more: [], reaches: [] },
      { status: "unknown", name: "analytics-production-events-1", image: "clickhouse/clickhouse-server:25.8", app: "analytics/production", service: "events", more: [], reaches: [] },
      { status: "unknown", name: "analytics-production-db-1", image: "postgres:17-alpine", app: "analytics/production", service: "db", more: [], reaches: [] },
    ],
  },
  {
    name: "tor-2", at: ago(24), minimum: "default", closed: true, isolated: true, agent: true, running: 9, containers: [],
    checks: checks({
      runc: { status: "failed", title: "runc 1.3.1 has known ways out of a container", detail: `Not fixed in that version: CVE-2025-31133, CVE-2025-52565, CVE-2025-52881. ${known}`, fix: "Update Docker's packages on the node (docker-ce and containerd.io, which has runc) to have runc 1.2.8 or 1.3.3 or newer. Restarting Docker restarts the node's containers." },
      reboot,
      lsm: { status: "unknown", title: "Whether AppArmor or SELinux holds containers isn't known", detail: "It couldn't be read inside a container: no space left on device." },
      minimum: { status: "warning", title: "Some apps run below the node's minimum, or may", detail: "The minimum is the default profile: shop/production, blog/production." },
    }),
  },
  { name: "hel-1", at: ago(24), minimum: "default", closed: true, isolated: true, agent: true, running: 6, containers: [], checks: checks() },
  { name: "mtl-1", at: ago(2), error: why, minimum: "default", closed: true, isolated: false, agent: true, running: 0, containers: [], checks: checks().map(lost) },
  {
    name: "", at: ago(24), minimum: "docker", closed: false, isolated: false, agent: true, running: 0, containers: [],
    checks: [
      ...checks().filter((c) => !["ingress", "host-ports", "minimum"].includes(c.id)),
      { id: "docktrine-port", status: "ok", title: "Docktrine is only reached through its proxy" },
      { id: "ssh", status: "warning", title: "SSH takes passwords", detail: "Anyone who reaches it can guess one, and whoever is root here controls every node.", fix: "Once a key works, set PasswordAuthentication no and KbdInteractiveAuthentication no in /etc/ssh/sshd_config, above any Include, and reload SSH." },
      { id: "beside", status: "ok", title: "No apps run beside Docktrine" },
      { id: "secrets-key", status: "warning", title: "The secrets key is kept beside the database", detail: "A copy of data/, such as a backup, opens every secret in it.", fix: "Put what's in data/secret.key in DOCKTRINE_SECRET_KEY in .env, restart Docktrine, and remove the file. Keep a copy apart from the backups: without the key the secrets are lost." },
      { id: "own-limits", status: "ok", title: "Docktrine's own containers have only what they need" },
    ],
  },
];

// ---- Environments

export interface Trial {
  state: "deploying" | "watching" | "going_back" | "kept" | "put_back" | "failed" | "unsure";
  security: SecurityProfile;
  previous: SecurityProfile;
  minutes: number;
  deployment: number;
  message?: string;
  reasons: { service?: string; text: string; add?: string }[];
  by: string;
  created_at: string;
  ended_at?: string;
}

export interface Quarantine {
  state: "on" | "lifting";
  reason?: string;
  by: string;
  at: string;
  // Lifted with a clean deploy: this one
  deployment?: number;
  routes_done: boolean;
  nodes: { server: string; done: boolean; error?: string; containers: { name: string; state: "paused" | "exited" }[] }[];
}

export interface Reads {
  // What it could read, and whether it was changed since the quarantine
  secrets: { key: string; updated_at: string }[];
  databases: { database: string; secret: string; updated_at: string }[];
  links: string[];
  node: string[];
}

export interface Env {
  app: string;
  env: string;
  image: string;
  deployment: number;
  // From docktrine.yaml, not the web UI
  manifest: boolean;
  // A stack's services; none for a single image
  services?: string[];
  // What a deploy that names none gets; and what runs, where that differs
  security: SecurityProfile;
  running?: SecurityProfile;
  host_ports?: string[];
  nodes: { node: string; below: string[]; unknown?: boolean }[];
  trial?: Trial;
  quarantine?: Quarantine;
  reads: Reads;
}

const none: Reads = { secrets: [], databases: [], links: [], node: [] };
const nginxNeeds = { user: "101", writable: ["/var/cache/nginx", "/run"] };

export const ENVS: Env[] = [
  {
    app: "shop", env: "production", image: "a stack of 3 services", deployment: 212, manifest: true, services: ["web", "worker", "db"],
    security: { profile: "strict", services: { worker: { profile: "docker" }, db: { profile: "strict", user: "70", writable: ["/run/postgresql"] } } },
    nodes: [{ node: "tor-1", below: [] }, { node: "tor-2", below: ["runs worker with the docker profile"] }],
    reads: { secrets: [{ key: "STRIPE_KEY", updated_at: ago(90 * D) }, { key: "SESSION_SECRET", updated_at: ago(90 * D) }], databases: [{ database: "shop-db", secret: "DATABASE_URL", updated_at: ago(30 * D) }], links: ["mailer/production"], node: [] },
  },
  {
    app: "notes", env: "production", image: "ghcr.io/example/notes:2.8.1", deployment: 88, manifest: true, security: { profile: "default" },
    nodes: [{ node: "hel-1", below: [] }], reads: { ...none, secrets: [{ key: "SESSION_SECRET", updated_at: ago(60 * D) }] },
  },
  {
    app: "metrics", env: "production", image: "prom/prometheus:v3.8.0", deployment: 31, manifest: true, security: { profile: "default", pids: 4096 }, host_ports: ["9100/tcp"],
    nodes: [{ node: "tor-1", below: [] }], reads: none,
  },
  {
    app: "billing", env: "production", image: "registry.example.com/billing:4.2.0", deployment: 140, manifest: true, security: { profile: "default" },
    nodes: [{ node: "tor-1", below: [] }], reads: { ...none, secrets: [{ key: "BANK_TOKEN", updated_at: ago(12 * D) }] },
  },
  {
    app: "blog", env: "production", image: "ghost:6-alpine", deployment: 54, manifest: false, security: { profile: "docker" },
    nodes: [{ node: "tor-2", below: ["has the capability NET_RAW", "can gain new privileges", "has no limit on processes"] }], reads: none,
  },
  {
    app: "analytics", env: "production", image: "a stack of 3 services", deployment: 19, manifest: true, services: ["web", "events", "db"], security: { profile: "docker" },
    nodes: [{ node: "tor-1", below: [], unknown: true }], reads: none,
  },
  {
    app: "forum", env: "production", image: "nginxinc/nginx-unprivileged:1.29", deployment: 66, manifest: false, security: { profile: "default" }, running: { profile: "strict" },
    nodes: [{ node: "hel-1", below: [] }], reads: none,
    trial: { state: "watching", security: { profile: "strict" }, previous: { profile: "default" }, minutes: 3, deployment: 66, reasons: [], by: "sam", created_at: ago(2) },
  },
  {
    app: "photos", env: "production", image: "ghcr.io/example/photos:3.1", deployment: 43, manifest: true, security: { profile: "default" },
    nodes: [{ node: "tor-1", below: [] }], reads: none,
    trial: {
      state: "put_back", security: { profile: "strict", user: "101" }, previous: { profile: "default" }, minutes: 3, deployment: 42, by: "sam", created_at: ago(50), ended_at: ago(48),
      message: "It didn't work with the strict profile: photos-production-2 restarted 3 times.",
      reasons: [{ text: "it writes to /var/cache/nginx and /run, which the strict profile makes read-only: add them to `writable`. What the image has there is hidden then, so use a volume for what it needs or should keep", add: "writable: [/var/cache/nginx, /run]" }],
    },
  },
  {
    app: "runner", env: "production", image: "ghcr.io/example/runner:1.4", deployment: 27, manifest: false, security: { profile: "strict", ...nginxNeeds, sandbox: "gvisor" },
    nodes: [{ node: "hel-1", below: [] }], reads: none,
    trial: { state: "kept", security: { profile: "strict", ...nginxNeeds, sandbox: "gvisor" }, previous: { profile: "default" }, minutes: 3, deployment: 27, reasons: [], by: "sam", created_at: ago(2 * D), ended_at: ago(2 * D - 4), message: "It ran for 3 minutes with the strict profile and nothing was wrong." },
  },
  {
    app: "crm", env: "production", image: "registry.example.com/crm:9.0", deployment: 71, manifest: true, security: { profile: "default" }, running: { profile: "strict", user: "1000" },
    nodes: [{ node: "tor-1", below: [] }], reads: none,
    trial: {
      state: "failed", security: { profile: "strict", user: "1000" }, previous: { profile: "default" }, minutes: 3, deployment: 71, by: "sam", created_at: ago(35), ended_at: ago(31),
      message: "It didn't work with the strict profile: crm-production-9 is unhealthy. Putting the old one back failed too: no space left on device.",
      reasons: [{ text: "it can't use /data/crm.sqlite, in its volume at /data, as user 1000: give the volume's files to that user first" }],
    },
  },
  {
    app: "feeds", env: "production", image: "ghcr.io/example/feeds:0.9", deployment: 13, manifest: false, security: { profile: "default" },
    nodes: [{ node: "hel-1", below: [] }], reads: none,
    trial: { state: "unsure", security: { profile: "strict" }, previous: { profile: "default" }, minutes: 3, deployment: 12, reasons: [], by: "sam", created_at: ago(5 * H), ended_at: ago(5 * H - 1), message: "Another deploy took its place before the watch was over, so whether the profile works isn't known." },
  },
  {
    app: "wiki", env: "production", image: "ghcr.io/example/wiki:5.0.2", deployment: 95, manifest: true, security: { profile: "default" }, nodes: [{ node: "tor-2", below: [] }, { node: "mtl-1", below: [] }],
    quarantine: {
      state: "on", reason: "Odd outgoing traffic since this morning", by: "sam", at: ago(130), routes_done: true,
      nodes: [
        { server: "tor-2", done: true, containers: [{ name: "wiki-production-1", state: "paused" }] },
        { server: "mtl-1", done: false, error: why, containers: [] },
      ],
    },
    reads: {
      secrets: [{ key: "SMTP_PASSWORD", updated_at: ago(100) }, { key: "SESSION_SECRET", updated_at: ago(200 * D) }],
      databases: [{ database: "wiki-db", secret: "DATABASE_URL", updated_at: ago(40 * D) }],
      links: ["search/production"],
      node: ["wiki-production-1 on tor-2: can write to the node's /srv/wiki"],
    },
  },
  {
    app: "status-page", env: "production", image: "louislam/uptime-kuma:2", deployment: 39, manifest: false, security: { profile: "default" }, nodes: [{ node: "hel-1", below: [] }],
    quarantine: { state: "on", by: "sam", at: ago(26 * H), deployment: 39, routes_done: true, nodes: [{ server: "hel-1", done: true, containers: [{ name: "status-page-production-1", state: "exited" }] }] },
    reads: { ...none, secrets: [{ key: "ADMIN_PASSWORD", updated_at: ago(25 * H) }] },
  },
];

export const nameOf = (e: { app: string; env: string }) => `${e.app}/${e.env}`;
export const envHref = (name: string, rest = "security") => `#/apps/${name.split("/").map(encodeURIComponent).join("/")}${rest ? `/${rest}` : ""}`;
export const machineHref = (m: { name: string } | string, rest = "") => {
  const name = typeof m === "string" ? m : m.name;
  return (name ? `#/security/nodes/${encodeURIComponent(name)}` : "#/security/gateway") + (rest ? `/${rest}` : "");
};
export const machineName = (m: { name: string }) => m.name || "The gateway";
