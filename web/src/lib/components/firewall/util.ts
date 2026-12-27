// The firewall page's sums, kept apart from the components so they can be
// tested. The merge is the server's lb.EffectiveFirewall.
import type { FirewallExclusion, Firewall, FirewallMode, LBRoute, LocalPatch, WAFEvent, WAFEventCount, WAFEventFilter } from "../../api";

// The handler's own defaults, for what neither the route nor the default sets
export const HANDLER_DEFAULTS = { paranoia: 1, body_limit: 128 << 10, uploads: "pass", others: "refuse" } as const;

export const MODES: { id: FirewallMode; label: string; hint: string }[] = [
  { id: "off", label: "Off", hint: "Nothing is inspected" },
  { id: "detect", label: "Detect", hint: "Log what matches, change nothing" },
  { id: "block", label: "Block", hint: "Refuse what matches with 403" },
];

// The routes a firewall can run on: HTTP, and not a redirect
export function inspectable(r: LBRoute): boolean {
  return r.kind === "http" && !r.options?.redirect;
}

// Apps' routes take theirs from docktrine.yaml's http.firewall on deploy;
// they can't be set from here
export function settable(r: LBRoute): boolean {
  return inspectable(r) && r.source !== "generated";
}

// Whether the route sets nothing of its own
export function followsDefault(r: LBRoute): boolean {
  const f = r.firewall;
  return !f || (!f.mode && !f.paranoia && !f.body_limit && !f.over_limit && !f.exclusions?.length && !f.patches_off?.length);
}

// What the route runs: its fields over the default's. Docktrine's own
// routes are off unless they set a mode.
export function effective(r: LBRoute, def: Firewall): Required<Pick<Firewall, "mode" | "paranoia" | "body_limit">> & Firewall {
  const own = r.firewall ?? {};
  const mode: FirewallMode = !inspectable(r) ? "off" : own.mode ?? (r.source === "system" ? "off" : def.mode ?? "off");
  return {
    mode,
    paranoia: own.paranoia || def.paranoia || HANDLER_DEFAULTS.paranoia,
    body_limit: own.body_limit || def.body_limit || HANDLER_DEFAULTS.body_limit,
    over_limit: {
      uploads: own.over_limit?.uploads || def.over_limit?.uploads || HANDLER_DEFAULTS.uploads,
      others: own.over_limit?.others || def.over_limit?.others || HANDLER_DEFAULTS.others,
      ...((own.over_limit?.upload_types ?? def.over_limit?.upload_types) ? { upload_types: own.over_limit?.upload_types ?? def.over_limit?.upload_types } : {}),
    },
    exclusions: own.exclusions ?? [],
    patches_off: own.patches_off ?? [],
  };
}

// 16384 → "16 KiB"
export function bytes(n: number): string {
  for (const [unit, size] of [["GiB", 1 << 30], ["MiB", 1 << 20], ["KiB", 1 << 10]] as const) {
    if (n >= size && n % size === 0) return `${n / size} ${unit}`;
    if (n >= size) return `${(n / size).toFixed(1)} ${unit}`;
  }
  return `${n} B`;
}

// "16 KiB" / "16k" / "16384" → bytes; NaN when it isn't a size
export function parseBytes(s: string): number {
  const m = s.trim().match(/^(\d+(?:\.\d+)?)\s*(b|k|kb|kib|m|mb|mib|g|gb|gib)?$/i);
  if (!m) return NaN;
  const unit = (m[2] ?? "b").toLowerCase()[0];
  return Math.round(Number(m[1]) * ({ b: 1, k: 1 << 10, m: 1 << 20, g: 1 << 30 } as Record<string, number>)[unit]);
}

// One line for a firewall: "detect, paranoia 1, 128 KiB inspected"
export function describe(f: Firewall): string {
  if (f.mode === "off") return "off";
  const parts = [f.mode ?? "off", `paranoia ${f.paranoia ?? HANDLER_DEFAULTS.paranoia}`, `${bytes(f.body_limit ?? HANDLER_DEFAULTS.body_limit)} of a body inspected`];
  if (f.exclusions?.length) parts.push(`${f.exclusions.length} rule${f.exclusions.length === 1 ? "" : "s"} excluded`);
  if (f.patches_off?.length) parts.push(`${f.patches_off.length} virtual patch${f.patches_off.length === 1 ? "" : "es"} off`);
  return parts.join(", ");
}

export const ACTIONS: Record<WAFEvent["action"], string> = {
  blocked: "Blocked",
  would_block: "Would block",
  logged: "Logged",
};

// The rule ID of a rate limit's events: a route's own limit, with its own
// mode, so no firewall rule to turn off
export const RATE_LIMIT_RULE = 429;
// And a new ban's: the request that made it
export const BAN_RULE = 403;

export function ruleLabel(e: Pick<WAFEvent, "rule_id" | "over_limit">): string {
  if (e.rule_id === 0) return e.over_limit === "refuse" ? "Body over the limit (refused)" : "Body over the limit";
  if (e.rule_id === RATE_LIMIT_RULE) return "Rate limit";
  if (e.rule_id === BAN_RULE) return "Ban";
  return String(e.rule_id);
}

// What's known about who sent it: how it was answered, what the visitor did
// before it, and whether it had a session. Rate limits and bans have none.
export function evidence(e: Pick<WAFEvent, "rule_id" | "status" | "client_ok" | "credentials">): { label: string; value: string }[] {
  if (e.rule_id === RATE_LIMIT_RULE || e.rule_id === BAN_RULE) return [];
  const known = <T>(v: T | null | undefined, say: (v: T) => string) => (v === null || v === undefined ? "Not known" : say(v));
  return [
    { label: "Answer", value: known(e.status, (s) => (s === 0 ? "None: refused by the firewall" : String(s))) },
    { label: "Ordinary requests before it", value: known(e.client_ok, (n) => (n >= 1000 ? "1,000 or more in an hour" : n === 0 ? "None in an hour" : `${n} in an hour`)) },
    { label: "Cookie or sign-in header", value: known(e.credentials, (c) => (c ? "Yes" : "No")) },
  ];
}

// API paths to pages: /api/routes/3 → #/routes/3, and an environment's logs
// with since and until → its Logs tab at that time
export function pageLink(path: string | undefined): string | undefined {
  if (!path) return undefined;
  const route = path.match(/^\/api\/routes\/(\d+)$/);
  if (route) return `#/routes/${route[1]}`;
  const logs = path.match(/^\/api\/apps\/([^/]+)\/([^/?]+)\/logs\?(.*)$/);
  if (logs) {
    const q = new URLSearchParams(logs[3]);
    const keep = new URLSearchParams();
    for (const k of ["since", "until"]) if (q.get(k)) keep.set(k, q.get(k)!);
    return `#/apps/${logs[1]}/${logs[2]}/logs?${keep}`;
  }
  return undefined;
}

// The page's filters, in its address (#/firewall?action=blocked&by=rule)
export const WINDOWS: { id: string; label: string; hours: number }[] = [
  { id: "1h", label: "Last hour", hours: 1 },
  { id: "24h", label: "Last 24 hours", hours: 24 },
  { id: "7d", label: "Last 7 days", hours: 24 * 7 },
  { id: "", label: "All kept", hours: 0 },
];

export interface PageFilter {
  route?: number;
  rule?: number;
  client?: string;
  action?: string;
  window?: string;
  by?: "" | "rule" | "route" | "client";
}

export function readQuery(query: string): PageFilter {
  const q = new URLSearchParams(query);
  const num = (k: string) => (q.get(k) && /^\d+$/.test(q.get(k)!) ? Number(q.get(k)) : undefined);
  const by = q.get("by");
  return {
    route: num("route"),
    rule: num("rule"),
    client: q.get("client") || undefined,
    action: q.get("action") || undefined,
    window: q.get("window") ?? "24h",
    by: by === "rule" || by === "route" || by === "client" ? by : "",
  };
}

export function writeQuery(f: PageFilter): string {
  const q = new URLSearchParams();
  if (f.route !== undefined) q.set("route", String(f.route));
  if (f.rule !== undefined) q.set("rule", String(f.rule));
  if (f.client) q.set("client", f.client);
  if (f.action) q.set("action", f.action);
  if ((f.window ?? "24h") !== "24h") q.set("window", f.window ?? "");
  if (f.by) q.set("by", f.by);
  return q.toString();
}

// The API's filter, the window counted back from now
export function apiFilter(f: PageFilter, now = new Date()): WAFEventFilter {
  const w = WINDOWS.find((x) => x.id === (f.window ?? "24h"));
  return {
    route: f.route,
    rule: f.rule,
    client: f.client,
    action: f.action,
    since: w?.hours ? new Date(now.getTime() - w.hours * 3600_000).toISOString().replace(/\.\d+Z$/, "Z") : undefined,
  };
}

// The path prefix an exclusion from an event starts with: the request's
// path, without its query
export function exclusionPath(p: string): string {
  const path = p.split(/[?#]/)[0];
  return path.startsWith("/") ? path : "/";
}

// The firewall stage of a route's diagram (RouteDiagram's waf)
export function diagramWaf(r: LBRoute, fw: Firewall & { mode: FirewallMode; paranoia: number }, stopped: number | null, from?: string): {
  mode: FirewallMode; paranoia: number; excluded: number; from: string; stopped: number | null; href?: string;
} {
  return {
    mode: fw.mode,
    paranoia: fw.paranoia,
    excluded: fw.exclusions?.length ?? 0,
    from: from ?? (r.source === "generated" ? (followsDefault(r) ? "Follows the default; docktrine.yaml can set it (http.firewall)" : "Set in docktrine.yaml (http.firewall)")
      : followsDefault(r) ? (r.source === "system" ? "Docktrine's own routes start off" : "Follows the default") : "Set on the route"),
    stopped: fw.mode === "off" ? null : stopped,
    href: `#/firewall/events?route=${r.id}${fw.mode === "block" ? "&action=blocked" : fw.mode === "detect" ? "&action=would_block" : ""}`,
  };
}

// Every word of a search is somewhere in one of the texts
export function matches(q: string, ...texts: string[]): boolean {
  const all = texts.join(" ").toLowerCase();
  return q.toLowerCase().split(/\s+/).every((w) => all.includes(w));
}

// A route's exclusions, by rule or by path, the biggest groups first: with
// dozens of them, most share one or the other
export interface ExclusionGroup { key: string; items: FirewallExclusion[] }
export function groupExclusions(list: FirewallExclusion[], by: "rule" | "path"): ExclusionGroup[] {
  const groups = new Map<string, FirewallExclusion[]>();
  for (const x of list) {
    const key = by === "rule" ? String(x.rule) : (x.path ?? "");
    groups.set(key, [...(groups.get(key) ?? []), x]);
  }
  return [...groups].map(([key, items]) => ({ key, items: items.sort((a, b) => a.rule - b.rule || (a.path ?? "").localeCompare(b.path ?? "")) }))
    // What's off on the whole route matters most
    .sort((a, b) => Number(b.key === "") - Number(a.key === "") || b.items.length - a.items.length || a.key.localeCompare(b.key));
}

// Local patches: off, only logging for now, or following each route's mode
export type LocalPatchState = "off" | "logging" | "active";

export function localPatchState(p: Pick<LocalPatch, "enabled" | "detect">): LocalPatchState {
  return !p.enabled ? "off" : p.detect ? "logging" : "active";
}

// The events of a local patch's own rules: LP-N has 4000000 + 100N to + 99
export function localPatchEvents(id: string, byRule: WAFEventCount[]): WAFEventCount[] {
  const lo = 4_000_000 + 100 * Number(id.replace("LP-", ""));
  return byRule.filter((g) => Number(g.key) >= lo && Number(g.key) < lo + 100);
}
