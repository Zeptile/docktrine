// What the Routes page's components share: how a route reads, its health in
// a word, and what counts as a problem.
import type { LBCertificates, LBRoute, LBStatus, LBPortStatus, RouteState, ServedCertificate } from "$lib/api";

export const sourceLabel: Record<string, string> = {
  generated: "app",
  custom: "custom",
  imported: "imported",
  system: "Docktrine",
  database: "database",
};

export const isL4 = (r: { kind: string }) => r.kind === "tcp" || r.kind === "udp";
// A tcp route's TLS mode ends TLS on the gateway (auto or an uploaded certificate)
export const terminates = (tls: string) => tls === "auto" || tls.startsWith("certificate:");
// Only on the WireGuard network: private hostnames and ports, and the
// private services apps offer each other
export const isPrivate = (r: Pick<LBRoute, "options">) => !!(r.options.private || r.options.service);
// Who can come in through it
export function privateFor(r: Pick<LBRoute, "kind" | "options">) {
  if (r.options.service) return "linked apps and devices";
  return isL4(r) ? "your nodes" : "your devices";
}
export const portKey = (r: LBRoute) => `${r.kind}/${r.listen_port}`;
export const lines = (s: string) => s.split(/[\s,]+/).map((x) => x.trim()).filter(Boolean);

// Where it listens: hostnames and paths, or the gateway port and SNI names
export function targets(r: LBRoute) {
  // A tcp or udp route's hostnames may come back null
  const hosts = r.hostnames ?? [];
  if (isL4(r)) return [portKey(r), ...hosts.map((h) => `SNI ${h}`)];
  const paths = r.match?.path_prefixes?.length ? r.match.path_prefixes : [""];
  return hosts.flatMap((h) => paths.map((p) => h + p));
}

export function to(r: LBRoute) {
  if (r.options.redirect) return `redirect to ${r.options.redirect.to}`;
  return r.backends.map((b) => ((b.weight ?? 1) > 1 ? `${b.address}=${b.weight}` : b.address) + (b.backup ? " (backup)" : "")).join(", ");
}

// Why a route can't have the backups it asks for, or "": the server's rules
// (validateBackups in internal/lb/policy.go), said before saving
export function backupProblem(r: Pick<LBRoute, "kind" | "backends" | "options">): string {
  const backups = r.backends.filter((b) => b.backup);
  const main = r.backends.filter((b) => !b.backup);
  if (!backups.length) return "";
  if (r.kind === "udp") return "A UDP route can't have backups: a dead UDP backend looks like a quiet one, so a backup would never take over.";
  if (!main.length) return "Every backend is a backup: at least one must be a main one.";
  const both = backups.find((b) => main.some((m) => m.address === b.address));
  if (both) return `${both.address} is both a main backend and a backup: keep one.`;
  const { balance, sticky } = r.options;
  if (balance === "first") return `Backups don't go with the policy ${balanceLabel.first}, which already fails over in the order of the list. Use one or the other.`;
  if (sticky && sticky !== "off") return "Backups don't go with sticky sessions. Turn those off, or have no backups.";
  if (r.backends.some((b) => (b.weight ?? 1) > 1)) return "Backups don't go with weights. Set every weight to 1, or have no backups.";
  return "";
}

// Phase 4's options, any of which turns on passive checks and retries
export function balancing(o: LBRoute["options"]) {
  return !!(o.health || o.balance || (o.sticky && o.sticky !== "off") || o.retries || o.max_requests || o.close_if_unhealthy);
}

export const balanceLabel: Record<string, string> = {
  round_robin: "Round robin",
  least_conn: "Fewest connections",
  random_two: "Better of two at random",
  first: "First healthy (failover)",
};

// What each policy does, in a line
export const balanceHelp: Record<string, string> = {
  round_robin: "Each backend in turn, by weight.",
  least_conn: "The backend with the fewest requests in flight: good when some requests are slow.",
  random_two: "Picks two at random and takes the less busy one: spreads load well across many gateways.",
  first: "Everything to the first healthy backend, in order; the next takes over when it fails.",
};

// A route's health checks and policy, in a line, or ""
export function policy(r: LBRoute) {
  const o = r.options;
  const backups = r.backends.filter((b) => b.backup).length;
  if (!balancing(o) && !backups) return "";
  const parts: string[] = [];
  if (o.health?.path) parts.push(`checks GET ${o.health.path}`);
  else if (o.health && r.kind === "tcp") parts.push(o.health.port ? `checks dial :${o.health.port}` : "checks dial");
  else parts.push("passive checks");
  parts.push((o.balance ?? "round_robin").replace("_", " "));
  if (o.sticky && o.sticky !== "off") parts.push(`sticky by ${o.sticky === "cookie" ? "cookie" : "client IP"}`);
  if (o.max_requests) parts.push(`max ${o.max_requests} per backend`);
  if (backups) parts.push(backups === 1 ? "1 backup" : `${backups} backups`);
  return parts.join(" · ");
}

// A tcp or udp route's port on the gateway, as lb status sees it
export function portState(r: LBRoute, status: LBStatus | null): LBPortStatus | undefined {
  if (!isL4(r) || !r.enabled) return undefined;
  return status?.ports?.find((p) => p.port === portKey(r) && p.routes.includes(r.name));
}
export const portLabel: Record<string, string> = {
  open: "port open",
  failed: "Firewall failed",
  unmanaged: "open it in your firewall",
  taken: "Port taken",
  "not loaded": "not loaded yet",
};

const day = 86_400_000;
export function daysLeft(c: { not_after: string }) {
  return Math.floor((new Date(c.not_after).getTime() - Date.now()) / day);
}
// The alerts' rule (lb.ServedCertificate.Expiring): 14 days for uploaded
// certificates, a sixth of their life for short-lived ACME ones
export function expiring(c: ServedCertificate) {
  let warn = 14 * day;
  const life = new Date(c.not_after).getTime() - new Date(c.not_before).getTime();
  if (!c.certificate_id && life > 0) warn = Math.min(warn, life / 6);
  return new Date(c.not_after).getTime() - Date.now() < warn;
}
export const dateOf = (t: string) => new Date(t).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });

// A route's certificates, worst first: what its hostnames are served
export type CertSummary = { level: "ok" | "warn" | "bad" | "none"; text: string; title: string };
export function certSummary(r: LBRoute, served: Map<string, ServedCertificate> | null): CertSummary | null {
  if (!served) return null;
  if (r.tls === "none" || !r.enabled) return { level: "none", text: "-", title: r.tls === "none" ? "No TLS" : "Off" };
  if (r.tls === "passthrough") return { level: "none", text: "the backend's", title: "Passed through: the backend holds the certificate" };
  const hosts = r.hostnames ?? [];
  if (!hosts.length) return { level: "none", text: "-", title: "" };
  let worst: CertSummary | null = null;
  const rank = { none: 0, ok: 1, warn: 2, bad: 3 };
  for (const h of hosts) {
    const c = served.get(h);
    const s: CertSummary = !c
      ? { level: "none", text: "not checked", title: `${h}: not checked yet` }
      : c.missing
        ? { level: "bad", text: "none yet", title: `${h}: ${c.error ?? "none yet"}` }
        : { level: expiring(c) ? "bad" : "ok", text: `${daysLeft(c)}d left`, title: `${h}: ${c.certificate_id ? "uploaded" : c.issuer}, ${c.names?.join(", ")}` };
    if (!worst || rank[s.level] > rank[worst.level] || (s.level === worst.level && s.level !== "none" && parseInt(s.text) < parseInt(worst.text))) worst = s;
  }
  return worst;
}

// A route's backends in a word, from /routes/state
export type Health = { level: "ok" | "warn" | "bad" | "none"; text: string; title: string };
export function health(r: LBRoute, st: RouteState | undefined, stateError: string | null): Health {
  if (!r.enabled) return { level: "none", text: "off", title: isL4(r) ? "Off routes keep their port: no other route can take it" : "Off: nothing is served" };
  if (r.options.redirect) return { level: "none", text: "redirect", title: `Redirects to ${r.options.redirect.to}` };
  if (!st) return { level: "none", text: "unknown", title: stateError ?? "Not known yet" };
  const all = st.backends;
  // The main backends count; the backups only when they're used, or down
  const b = all.filter((x) => !x.backup);
  const backups = all.filter((x) => x.backup);
  // A replica the gateway sends nothing to (starting, lost) isn't healthy
  const healthy = b.filter((x) => x.state === "healthy" && x.address).length;
  const bad = b.filter((x) => x.state === "unhealthy" || (!x.address && x.replica)).length;
  const unchecked = b.filter((x) => x.state === "not_checked").length;
  const checked = b.filter((x) => x.state !== "not_checked" && x.state !== "unknown").length;
  if (!b.length) return { level: "bad", text: "no backends", title: "Nothing to send to" };
  const title = all.map((x) => `${x.backup ? "backup " : ""}${x.address ?? `replica ${x.replica?.ordinal} on ${x.node}`}: ${x.state.replace("_", " ")}${x.error ? ` (${x.error})` : ""}`).join("\n");
  if (st.on_backups) return { level: "warn", text: "on its backups", title: `Every main backend is down\n${title}` };
  const down = backups.filter((x) => x.state === "unhealthy").length;
  const backupDown = backups.length === 1 ? "backup down" : `${down}/${backups.length} backups down`;
  if (checked === 0) {
    if (down) return { level: "warn", text: backupDown, title };
    const unknown = b.some((x) => x.state === "unknown");
    return { level: "none", text: unknown ? "unknown" : "not checked", title: unknown ? b.find((x) => x.error)?.error ?? stateError ?? "The load balancer can't be asked yet" : "Nothing checks these backends" };
  }
  // Without health checks only failures are known, not who is healthy
  if (healthy === 0 && unchecked) return { level: "warn", text: `${bad}/${b.length} failing`, title };
  if (healthy === 0) return { level: "bad", text: `0/${b.length} healthy`, title };
  if (down) return { level: "warn", text: `${healthy}/${b.length} healthy, ${backupDown}`, title };
  if (bad > 0) return { level: "warn", text: `${healthy}/${b.length} healthy`, title };
  return { level: "ok", text: `${healthy}/${b.length} healthy`, title };
}

// A few errors on a quiet route aren't a problem: at least 5 errors and 5%
export const errorRate = (st: RouteState | undefined) => {
  const t = st?.traffic;
  if (!t?.requests || t.errors_5xx === null) return 0;
  return t.errors_5xx / t.requests;
};
export const manyErrors = (st: RouteState | undefined) => (st?.traffic.errors_5xx ?? 0) >= 5 && errorRate(st) >= 0.05;

export const levelClass: Record<string, string> = { ok: "text-success", warn: "text-warning", bad: "text-destructive", none: "text-muted-foreground" };

// Requests or connections, short
export function count(n: number | null | undefined) {
  if (n === null || n === undefined) return "-";
  if (n < 1000) return String(n);
  if (n < 1_000_000) return `${(n / 1000).toFixed(n < 10_000 ? 1 : 0)}k`;
  return `${(n / 1_000_000).toFixed(1)}M`;
}

export const ms = (v: number | null | undefined) => (v === null || v === undefined ? "-" : v < 10 ? `${v.toFixed(1)} ms` : `${Math.round(v)} ms`);

// The first backend whose address is in the network (a CIDR, "" for none).
// Names aren't looked up.
export function inNetwork(backends: LBRoute["backends"], cidr: string): string {
  const bits = (ip: string) => {
    const p = ip.split(".").map(Number);
    return p.length === 4 && p.every((n) => Number.isInteger(n) && n >= 0 && n < 256) ? p.reduce((a, n) => a * 256 + n, 0) : null;
  };
  const [base, len] = cidr.split("/");
  const net = bits(base);
  if (net === null) return "";
  const size = 2 ** (32 - Number(len));
  return backends.find((b) => {
    const ip = bits((b.address ?? "").replace(/:\d*$/, ""));
    return ip !== null && Math.floor(ip / size) === Math.floor(net / size);
  })?.address ?? "";
}

// How a route's TLS is done, in words; certs names uploaded certificates
export function tlsLabel(route: LBRoute, certs?: LBCertificates | null): string {
  if (route.tls === "auto") return isL4(route) ? "Ended here, automatic certificate" : "Automatic certificate";
  if (route.tls === "none") return isL4(route) ? "None: plain " + route.kind.toUpperCase() : "None: plain HTTP";
  if (route.tls === "passthrough") return "Passed through: the backend holds the certificate";
  if (route.tls.startsWith("certificate:")) return `Uploaded certificate ${certs?.uploaded.find((c) => `certificate:${c.id}` === route.tls)?.name ?? route.tls.slice(12)}`;
  return route.tls;
}
