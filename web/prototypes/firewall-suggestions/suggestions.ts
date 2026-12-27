// GET /firewall/suggestions and what the screens make of it. Step 10 moves
// the calls to $lib/api and the rest beside the components.
import { api, ApiError, type FirewallExclusion, type FirewallMode } from "$lib/api";

export interface Suggestion {
  rule: number;
  message: string;
  // Empty: all over the route
  path: string;
  answer: "likely" | "unclear" | "left_alone";
  exclusion: FirewallExclusion | null;
  for: string[];
  against: string[];
  requests: number;
  visitors: number;
  customers: number;
  sessions: number;
  // Requests nobody knows this of: an older gateway sent no evidence
  unknown: number;
  methods: string[];
  variables: string[];
  paths: string[];
  path_count: number;
  also: string[];
  also_count: number;
  joined: boolean;
  first: string;
  last: string;
}

export interface PutAway { rule: number; path: string; reason: string; put_away_by: string; put_away_at: string }

export interface RouteSuggestions {
  route_id: number;
  route_name: string;
  app?: string;
  env?: string;
  mode: FirewallMode;
  since: string;
  events: number;
  cut: boolean;
  unknown: number;
  over_limit: number;
  exclusions: FirewallExclusion[];
  likely: number;
  unclear: number;
  left_alone: number;
  suggestions: Suggestion[];
  put_away: PutAway[];
}

async function call<T>(path: string, method = "GET", body?: unknown): Promise<T> {
  const r = await fetch(`/api${path}`, { method, headers: { "Content-Type": "application/json" }, body: body === undefined ? undefined : JSON.stringify(body) });
  const text = await r.text();
  const data = text ? JSON.parse(text) : undefined;
  if (!r.ok) throw new ApiError(r.status, data?.error ?? "the server didn't answer");
  return data;
}

export const suggestionsOf = (route: number) => call<RouteSuggestions>(`/firewall/suggestions?route=${route}`);
export const putAway = (route: number, s: Pick<Suggestion, "rule" | "path">, reason: string) =>
  call(`/routes/${route}/firewall/put-away`, "POST", { rule: s.rule, path: s.path, reason });
export const undoPutAway = (route: number, p: PutAway) =>
  call(`/routes/${route}/firewall/put-away?${new URLSearchParams({ rule: String(p.rule), path: p.path })}`, "DELETE");

export interface Loaded {
  views: RouteSuggestions[];
  // Routes that couldn't be judged, by name
  failed: { name: string; error: string }[];
}

// The API judges one route at a time, and that isn't free: only those the
// firewall refused something on, or would have, and one after the other
export async function loadAll(): Promise<Loaded> {
  const since = new Date(Date.now() - 7 * 86_400_000).toISOString().replace(/\.\d+Z$/, "Z");
  const counts = await Promise.all(["blocked", "would_block"].map((action) => api.firewall.counts("route", { since, action }, 1000)));
  const routes = new Map(counts.flatMap((c) => c.groups).filter((g) => g.key).map((g) => [Number(g.key), g.route_name ?? `Route ${g.key}`]));
  const out: Loaded = { views: [], failed: [] };
  for (const [id, name] of routes) await loadOne(id, name, out);
  return out;
}

export async function loadOne(id: number, name: string, out: Loaded = { views: [], failed: [] }): Promise<Loaded> {
  try {
    out.views.push(await suggestionsOf(id));
  } catch (e) {
    out.failed.push({ name, error: e instanceof ApiError ? e.message : "the server didn't answer" });
  }
  return out;
}

export const likely = (l: Loaded | null) => l?.views.reduce((n, v) => n + v.likely, 0) || undefined;

// The open one, in the page's address (item=3:943110:/api/bookings)
export const itemOf = (route: number, s: Pick<Suggestion, "rule" | "path">) => `${route}:${s.rule}:${s.path}`;

// The section of docktrine.yaml an environment is in
export const section = (env: string) => (env.startsWith("preview-") ? "preview" : env);

// As exclusions.Snippet in Go
export function snippet(list: Suggestion[]): string {
  const lines = list.filter((s) => s.exclusion).flatMap(({ message, exclusion }) => {
    const path = exclusion!.path ?? "/";
    return [...(message ? [`      # ${message}`] : []), `      - { rule: ${exclusion!.rule}, path: ${/^\/[A-Za-z0-9/_.~+-]*$/.test(path) ? path : `"${path}"`} }`];
  });
  return ["http:", "  firewall:", "    exclusions:", ...lines].join("\n");
}

export const plural = (n: number, what: string) => `${n.toLocaleString()} ${what}${n === 1 ? "" : "s"}`;
export const sentence = (s: string) => s.replace(/^./, (c) => c.toUpperCase());
