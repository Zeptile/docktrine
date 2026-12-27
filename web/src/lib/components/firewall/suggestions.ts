// What the screens make of the firewall's suggestions (GET
// /firewall/suggestions), kept apart from the components so it can be tested
import type { api, FirewallSuggestion, RouteSuggestions } from "../../api";

export interface Loaded {
  views: RouteSuggestions[];
  // Routes that couldn't be judged, by name
  failed: { name: string; error: string }[];
}

// api.firewall: the tests can't load it
type Calls = Pick<typeof api.firewall, "counts" | "suggestions">;
type Judge = Pick<Calls, "suggestions">;
// An ApiError's, 0 for what isn't an answer
const status = (e: unknown): number => (e as { status?: number } | null)?.status ?? 0;
const reason = (e: unknown) => (status(e) ? (e as Error).message : "the server didn't answer");

// The API judges one route at a time, and that isn't free: only those the
// firewall refused something on, or would have, and one after the other
export async function loadAll(calls: Calls): Promise<Loaded> {
  const since = new Date(Date.now() - 7 * 86_400_000).toISOString().replace(/\.\d+Z$/, "Z");
  const counts = await Promise.all(["blocked", "would_block"].map((action) => calls.counts("route", { since, action }, 1000)));
  const routes = new Map(counts.flatMap((c) => c.groups).filter((g) => g.key).map((g) => [Number(g.key), g.route_name ?? `Route ${g.key}`]));
  const out: Loaded = { views: [], failed: [] };
  for (const [id, name] of routes) {
    try {
      out.views.push(await calls.suggestions(id));
    } catch (e) {
      // Events outlive their route: one that's gone needs nothing
      if (status(e) !== 404) out.failed.push({ name, error: reason(e) });
    }
  }
  return out;
}

export async function loadOne(calls: Judge, id: number, name: string): Promise<Loaded> {
  try {
    return { views: [await calls.suggestions(id)], failed: [] };
  } catch (e) {
    return { views: [], failed: [{ name, error: reason(e) }] };
  }
}

// One route's judged again, in the place it had
export async function reload(calls: Judge, l: Loaded, v: RouteSuggestions): Promise<Loaded> {
  const one = await loadOne(calls, v.route_id, v.route_name);
  return { views: l.views.flatMap((x) => (x.route_id === v.route_id ? one.views : [x])), failed: [...l.failed, ...one.failed] };
}

// How many are likely, for a tab: nothing rather than 0
export const likely = (l: Loaded | null) => l?.views.reduce((n, v) => n + v.likely, 0) || undefined;

// The open one, in the page's address (item=3:943110:/api/bookings)
export const itemOf = (route: number, s: Pick<FirewallSuggestion, "rule" | "path">) => `${route}:${s.rule}:${s.path}`;

// The section of docktrine.yaml an environment is in
export const section = (env: string) => (env.startsWith("preview-") ? "preview" : env);

// The app was launched from the UI, so there's no file for its exclusions
export const noFile = (v: Pick<RouteSuggestions, "origin">) => v.origin === "ui";

// A rule's message as a comment: on one line, whatever is in it
function comment(s: string): string {
  const line = [...s.replace(/\s+/g, " ").replace(/\p{C}/gu, "").trim()];
  return line.length > 120 ? `${line.slice(0, 119).join("").trim()}…` : line.join("");
}

// The lines for docktrine.yaml, as exclusions.Snippet has them in Go
export function snippet(list: Pick<FirewallSuggestion, "message" | "exclusion">[]): string {
  const lines = list.flatMap(({ message, exclusion }) => {
    if (!exclusion) return [];
    const path = exclusion.path ?? "";
    const about = comment(message);
    return [
      ...(about ? [`      # ${about}`] : []),
      `      - { rule: ${exclusion.rule}${path ? `, path: ${/^\/[A-Za-z0-9/_.~+-]*$/.test(path) ? path : `"${path}"`}` : ""} }`,
    ];
  });
  return ["http:", "  firewall:", "    exclusions:", ...lines].join("\n");
}

export const plural = (n: number, what: string) => `${n.toLocaleString()} ${what}${n === 1 ? "" : "s"}`;
export const sentence = (s: string) => s.replace(/^./, (c) => c.toUpperCase());
