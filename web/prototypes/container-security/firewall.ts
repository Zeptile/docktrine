// The API's answers about the made-up install's firewall; the rest are
// mock.ts's. Changes last as long as the session. The reasons are copied from
// internal/suggest.
import type { FirewallExclusion, FirewallMode, FirewallSuggestion as Suggestion, PutAwaySuggestion as PutAway, RouteSuggestions } from "../../src/lib/api";
import { mock as others, type Answer } from "./mock";

const H = 3_600_000;
const ago = (hours: number) => new Date(Date.now() - hours * H).toISOString();
const ok = (body: unknown, status = 200): Answer => ({ status, body });
const no = (status: number, error: string): Answer => ({ status, body: { error } });

interface Route { id: number; name: string; app?: string; mode: FirewallMode; own?: boolean; exclusions: FirewallExclusion[]; suggestions: Suggestion[]; put_away: PutAway[]; left_alone: number; over_limit: number }

const FORM = "the rule looks at the request's form, not at what's in it";
const VALUE = "the rule looks at what's in the request, where an attack and a customer's text look alike";
const used = (n: number, sessions: number) => `${n} visitor${n === 1 ? "" : "s"} used the app normally before, ${sessions} with a session`;
const s = (x: Pick<Suggestion, "rule" | "message" | "path" | "requests" | "customers" | "sessions" | "methods" | "variables" | "paths"> & Partial<Suggestion>): Suggestion => ({
  answer: "unclear", exclusion: null, visitors: x.customers, for: [used(x.customers, x.sessions)], against: [], unknown: 0, path_count: x.paths.length, also: [], also_count: 0, joined: false, first: ago(140), last: ago(1), ...x,
});
const likely = (x: Parameters<typeof s>[0]): Suggestion => { const y = s(x); return { ...y, answer: "likely", exclusion: { rule: y.rule, path: y.path }, for: [...y.for, FORM] }; };

const ROUTES = (): Route[] => [
  {
    id: 3, name: "shop/production", app: "shop", mode: "block", own: true, exclusions: [{ rule: 920420, path: "/api/beacon" }], left_alone: 14, over_limit: 2,
    suggestions: [
      likely({ rule: 911100, message: "Method is not allowed by policy", path: "/api/bookings/", requests: 41, customers: 9, sessions: 9, methods: ["DELETE", "PATCH"], variables: ["REQUEST_METHOD"], paths: ["/api/bookings/1042", "/api/bookings/1043", "/api/bookings/1051", "/api/bookings/1066/seats"], path_count: 23, joined: true, last: ago(0.2) }),
      likely({ rule: 943110, message: "Possible Session Fixation Attack: SessionID Parameter Name with Off-Domain Referer", path: "/api/bookings", requests: 15, customers: 4, sessions: 4, methods: ["POST"], variables: ["ARGS_NAMES:json.sessionId"], paths: ["/api/bookings"], also: ["/api/bookings-export"], also_count: 1, last: ago(3) }),
      s({ rule: 942100, message: "SQL Injection Attack Detected via libinjection", path: "/search", requests: 12, visitors: 7, customers: 5, sessions: 2, methods: ["GET"], variables: ["ARGS:q"], paths: ["/search"], against: [VALUE, "2 customers had a session, of the 3 it takes"], last: ago(5) }),
      s({ rule: 941100, message: "XSS Attack Detected via libinjection", path: "/api/reviews", requests: 6, customers: 3, sessions: 3, methods: ["POST"], variables: ["ARGS:json.text"], paths: ["/api/reviews"], against: [VALUE, "the same requests also matched 941160, so this alone wouldn't let them pass"], last: ago(30) }),
    ],
    put_away: [{ rule: 911100, path: "/api/import", reason: "A partner's old script; they know", put_away_by: "Robin Vale", put_away_at: ago(50) }],
  },
  {
    id: 5, name: "cms.example.com", mode: "detect", own: true, exclusions: [], left_alone: 3, over_limit: 0, put_away: [],
    suggestions: [
      likely({ rule: 911100, message: "Method is not allowed by policy", path: "/api/posts/", requests: 22, customers: 3, sessions: 3, methods: ["PUT"], variables: ["REQUEST_METHOD"], paths: ["/api/posts/118", "/api/posts/121"], joined: true, for: [used(3, 3), "the app answered 22 of 22 requests it got"], last: ago(2) }),
      s({ rule: 932235, message: "Remote Command Execution: Unix Command Injection (command without evasion)", path: "/api/posts", requests: 4, customers: 1, sessions: 1, methods: ["POST"], variables: ["ARGS:json.body"], paths: ["/api/posts"], for: [used(1, 1), "the app answered 4 of 4 requests it got"], against: [VALUE, "1 customer had a session, of the 3 it takes"], last: ago(26) }),
    ],
  },
  { id: 7, name: "blog/production", app: "blog", mode: "block", exclusions: [], left_alone: 9, over_limit: 0, suggestions: [], put_away: [] },
  { id: 8, name: "notes/production", app: "notes", mode: "off", own: true, exclusions: [], left_alone: 0, over_limit: 0, suggestions: [], put_away: [] },
];

// view: mock.ts's, or for the firewall firewall- and one of these: empty (nothing to suggest), quiet (nothing
// matched at all), off, old (an older gateway), error (one route can't be
// judged), long (names), slow (judging never ends), launched (shop has no
// docktrine.yaml) or viewer
export function mock(session: string) {
  const view = session.startsWith("firewall-") ? session.slice(9) : "";
  const rest = others(view === "viewer" ? view : view ? "" : session);
  let routes = ROUTES();
  if (view === "empty" || view === "quiet" || view === "off") routes = routes.map((r) => ({ ...r, suggestions: [], put_away: [], over_limit: 0, left_alone: view === "empty" ? r.left_alone : 0, mode: view === "off" ? "off" : r.mode }));
  // It sends no evidence, so nobody is known to be a customer
  if (view === "old") for (const r of routes) r.suggestions = r.suggestions.map((x) => ({ ...x, answer: "unclear", exclusion: null, customers: 0, sessions: 0, unknown: x.requests, for: [], against: ["the load balancer's image was too old to say how its visitors used the app"], also: [], also_count: 0, joined: false }));
  if (view === "long") routes = JSON.parse(JSON.stringify(routes).replaceAll("cms.example.com", "content-management-system.production.eu-central-1.example.com").replaceAll("/api/bookings", "/api/v2/organisations/reservations-and-appointments/recurring-bookings").replaceAll("they know", "they know, and will move to the new interface once their own release is out in the spring of next year"));

  const plain = (r: Route) => ({ id: r.id, name: r.name, kind: "http", hostnames: [r.app ? `${r.app}.example.com` : r.name], match: {}, backends: [{ address: "10.90.0.21:8080" }], tls: "acme", options: {}, priority: 0, source: r.app ? "generated" : "custom", enabled: true, created_at: ago(2000), updated_at: ago(90), app: r.app, env: r.app && "production", firewall: r.own ? { mode: r.mode, exclusions: r.exclusions } : undefined });
  const judged = (r: Route): RouteSuggestions => {
    const n = (a: string) => r.suggestions.filter((x) => x.answer === a).length;
    return { route_id: r.id, route_name: r.name, app: r.app, env: r.app && "production", origin: view === "launched" && r.app === "shop" ? "ui" : undefined, mode: r.mode, since: ago(168), events: 400, cut: false, unknown: r.suggestions.reduce((a, x) => a + x.unknown, 0), over_limit: r.over_limit, exclusions: r.exclusions, likely: n("likely"), unclear: n("unclear"), left_alone: r.left_alone, suggestions: r.suggestions, put_away: r.put_away };
  };
  // An event for each path, as many as there are; what was left alone has none
  const events = () => routes.flatMap((r) => r.suggestions.flatMap((x, i) => x.paths.map((path, j) => ({
    id: r.id * 1000 + i * 100 + j, gateway: "gw", time: x.last, request_id: `req-${r.id}${i}${j}`, route_id: r.id, route_name: r.name, app: r.app, env: r.app && "production", client: `203.0.113.${10 + j}`, method: x.methods[0], host: plain(r).hostnames[0], path, rule_id: x.rule, message: x.message, variable: x.variables[0],
    action: r.mode === "block" ? "blocked" : "would_block", status: x.unknown ? null : r.mode === "block" ? 0 : 200, client_ok: x.unknown ? null : 12, credentials: x.unknown ? null : true, links: { route: `/api/routes/${r.id}` },
  }))));
  const takenAway = new Map<string, Suggestion>();

  return function answer(method: string, path: string, query: URLSearchParams, body: any): Answer | undefined | "never" {
    const [a, b, c, d] = path.split("/").slice(1).map(decodeURIComponent);
    const get = method === "GET";
    const filtered = () => events().filter((e) => (!query.get("route") || String(e.route_id) === query.get("route")) && (!query.get("rule") || String(e.rule_id) === query.get("rule")) && (!query.get("action") || e.action === query.get("action")) && (!query.get("client") || e.client === query.get("client")));

    if (a === "firewall" && b === "suggestions") {
      if (view === "slow") return "never";
      const r = routes.find((x) => String(x.id) === query.get("route"));
      return !r ? no(404, "route not found") : view === "error" && r.id === 3 ? no(500, "database is locked") : ok(judged(r));
    }
    if (a === "firewall" && b === "events" && c === "counts") {
      if (query.get("by") === "route") {
        // Also those whose events were all left alone
        const on = routes.filter((r) => (query.get("route") ?? String(r.id)) === String(r.id) && r.mode !== "off" && (r.suggestions.length || r.left_alone) && query.get("action") !== (r.mode === "block" ? "would_block" : "blocked"));
        return ok({ by: "route", groups: on.map((r) => { const n = r.suggestions.reduce((t, x) => t + x.requests, r.left_alone); return { key: String(r.id), route_name: r.name, app: r.app, env: r.app && "production", events: n, requests: n, blocked: r.mode === "block" ? n : 0, first: ago(140), last: ago(1) }; }) });
      }
      const groups = new Map<string, any>();
      for (const e of filtered()) {
        const key = String(query.get("by") === "client" ? e.client : e.rule_id);
        const g = groups.get(key) ?? { key, message: e.message, events: 0, requests: 0, blocked: 0, first: e.time, last: e.time };
        groups.set(key, { ...g, events: g.events + 1, requests: g.requests + 1, blocked: g.blocked + Number(e.action === "blocked") });
      }
      return ok({ by: query.get("by"), groups: [...groups.values()] });
    }
    if (a === "firewall" && b === "events") return ok({ events: filtered(), before: null });
    if (a === "lb" && b === "settings") return ok({ router: "lb", acme_email: "", acme_ca: "", unknown_host: "404", nosni_default: "reject", http3: true, dns_provider: "", dns_token_set: false, dns_wildcards: [], firewall: { mode: view === "off" ? "off" : "block" }, firewall_events: {}, trusted_proxies: [], bans: { enabled: false, hits: 20, window: "10m0s", first: "10m0s", longest: "24h0m0s", allow: [], own_hostnames: false } });
    if (a === "lb") return ok({ mode: "live", router: "lb", container: "docktrine-lb", image: "", want_image: "", container_state: "running", in_sync: true, served: [], certificates: [] });
    if (a === "routes" && !b) return ok(routes.map(plain));
    if (a === "routes" && b !== "state") {
      const r = routes.find((x) => String(x.id) === b);
      if (!r) return no(404, "route not found");
      if (!c && get) return ok(plain(r));
      if (c === "firewall" && d === "put-away") {
        const rule = Number(body?.rule ?? query.get("rule"));
        const at = body?.path ?? query.get("path");
        const key = `${r.id} ${rule} ${at}`;
        if (method === "POST") {
          const x = r.suggestions.find((y) => y.rule === rule && y.path === at);
          if (!x) return no(404, "no suggestion has that rule and path");
          takenAway.set(key, x);
          r.suggestions = r.suggestions.filter((y) => y !== x);
          r.put_away.unshift({ rule, path: at, reason: body.reason, put_away_by: "Sam Porter", put_away_at: ago(0) });
          return ok(r.put_away[0], 201);
        }
        r.put_away = r.put_away.filter((p) => p.rule !== rule || p.path !== at);
        const back = takenAway.get(key);
        if (back) r.suggestions = [back, ...r.suggestions].sort((x, y) => x.answer.localeCompare(y.answer) || y.customers - x.customers);
        return { status: 204 };
      }
      if (c === "firewall" && d === "exclusions") {
        const dry = query.get("dry_run") === "true";
        if (!dry) {
          r.exclusions = [...r.exclusions, body];
          r.suggestions = r.suggestions.filter((x) => x.rule !== body.rule || (body.path && !x.path.startsWith(body.path)));
        }
        return ok({ action: "update", dry_run: dry, loaded: true, route: plain(r) });
      }
      return;
    }
    const found = rest(method, path, query, body);
    if (a === "apps" && c && !d && get && found && found !== "never" && found.status === 200) {
      const r = routes.find((x) => x.name === `${b}/${c}`);
      return ok({ ...(found.body as object), ...(r ? { firewall: { route_id: r.id, firewall: { mode: r.mode, paranoia: 1, body_limit: 131072, exclusions: r.exclusions }, from: r.own ? "docktrine.yaml" : "default" } } : {}) });
    }
    return found;
  };
}
