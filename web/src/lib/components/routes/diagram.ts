// The traffic diagrams' facts and geometry, without any drawing: what each
// backend is doing, who gets which share, which routes to show, and where the
// boxes and lines go. Only types are imported, so Node runs its tests as is.
import type { BackendState, RouteTraffic } from "$lib/api";

export type Level = "ok" | "warn" | "bad" | "none";
export type Icon = "ok" | "failing" | "draining" | "lost" | "asleep" | "standby" | "backup" | "waiting" | "unchecked" | "unknown" | "off";

export interface Spot {
  key: string;
  node: string;
  label: string;
  sub: string;
  level: Level;
  icon: Icon;
  status: string;
  // Used only when every main backend is down
  backup: boolean;
  // New requests go there now, as the gateway says; null when it can't tell
  takes: boolean | null;
  // Its part of the route's traffic now, 0 to 1; null when that isn't known
  share: number | null;
  requests: number | null;
}
export interface Group { key: string; node: string; backup: boolean; note: string; spots: Spot[] }

// What a backend is doing, in a word. What the gateway sends it wins over
// what we'd expect: with none healthy, it may try a failing one anyway.
export function describe(b: BackendState): { level: Level; icon: Icon; status: string } {
  if (b.backup) {
    const is = describe({ ...b, backup: false });
    if (b.takes_traffic) return { ...is, status: `backup in use, ${is.status}` };
    // An older load balancer image can't use backups
    if (is.icon === "unknown" && b.takes_traffic === false) return { ...is, status: "backup, not used" };
    if (is.icon !== "standby") return { ...is, status: `backup, ${is.status}` };
    return { ...is, icon: "backup", status: b.state === "healthy" ? "backup, healthy" : "backup, not checked" };
  }
  const r = b.replica;
  if (!b.takes_traffic) {
    if (r?.node_status === "asleep") return { level: "none", icon: "asleep", status: "asleep" };
    if (r?.lost) return { level: "bad", icon: "lost", status: "lost" };
  }
  if (b.state === "draining" || (!b.address && r?.state === "draining")) return { level: "warn", icon: "draining", status: "draining" };
  if (b.state === "unhealthy") return { level: "bad", icon: "failing", status: b.takes_traffic ? "failing, tried anyway" : "failing" };
  if (!b.address) return { level: "warn", icon: "waiting", status: r && r.state !== "running" ? r.state : "not in use yet" };
  if (b.state === "unknown") return { level: "none", icon: "unknown", status: "unknown" };
  if (b.takes_traffic === false) return { level: b.state === "healthy" ? "ok" : "none", icon: "standby", status: b.state === "healthy" ? "standby, healthy" : "standby, not checked" };
  return b.state === "healthy" ? { level: "ok", icon: "ok", status: "healthy" } : { level: "none", icon: "unchecked", status: "not checked" };
}

// Each backend's share of the traffic now. Counts cover 5 minutes, so one
// that just failed still has some: only those taking traffic share it. If
// none of those has answered yet (a standby just took over), they split it.
export function shares(backends: BackendState[]): (number | null)[] {
  const taking = backends.filter((b) => b.takes_traffic);
  const known = taking.every((b) => b.requests !== null);
  const sum = taking.reduce((a, b) => a + (b.requests ?? 0), 0);
  return backends.map((b) => {
    if (b.takes_traffic === null) return null;
    if (!b.takes_traffic) return 0;
    if (!known) return null;
    return sum ? b.requests! / sum : 1 / taking.length;
  });
}

// A route's backends by node, the backups apart and last. Replicas go by number, so a lost one (which
// the API lists last) keeps its place; others keep the route's order, which
// is also the order of failover.
export function groups(backends: BackendState[]): Group[] {
  const part = shares(backends);
  const order = backends.map((_, i) => i).sort((a, b) => Number(!!backends[a].backup) - Number(!!backends[b].backup) || (backends[a].replica?.ordinal ?? 0) - (backends[b].replica?.ordinal ?? 0) || a - b);
  const out: Group[] = [];
  const seen = new Map<string, number>();
  for (const i of order) {
    const b = backends[i];
    const node = b.node ?? "";
    const backup = !!b.backup;
    let key = b.replica ? `r${b.replica.ordinal}@${node}` : (b.address ?? `b${i}`);
    const n = seen.get(key) ?? 0;
    seen.set(key, n + 1);
    if (n) key += `#${n}`;
    const ns = b.replica?.node_status;
    let g = out.find((x) => x.node === node && x.backup === backup);
    if (!g) out.push((g = { key: `${backup ? "backup" : "main"}@${node}`, node, backup, note: ns && ns !== "up" ? ns : "", spots: [] }));
    g.spots.push({
      key, node, backup, ...describe(b), takes: b.takes_traffic, share: part[i], requests: b.requests,
      label: b.replica ? `Replica ${b.replica.ordinal}${b.replica.extra ? " (extra)" : ""}` : (b.address ?? "-"),
      sub: b.replica ? (b.address ?? "") : "",
    });
  }
  return out;
}

// The backends of an environment's routes, as one: they share replicas, so
// each is there once, with the port every route has on it. on[i] is what
// route i has there.
export interface SharedSpot extends Omit<Spot, "share" | "requests" | "takes"> {
  on: (Spot | null)[];
  // Its ports there, when routes have different ones; sub is then the host
  ports: string[];
}
export interface SharedGroup extends Omit<Group, "spots"> { spots: SharedSpot[] }

const host = (address: string) => address.replace(/:\d+$/, "");
export function merge(routes: Group[][]): SharedGroup[] {
  const severity: Record<Level, number> = { none: 0, ok: 1, warn: 2, bad: 3 };
  const out: SharedGroup[] = [];
  routes.forEach((gs, i) => gs.forEach((g) => {
    let into = out.find((x) => x.key === g.key);
    if (!into) out.push((into = { ...g, spots: [] }));
    into.note ||= g.note;
    for (const s of g.spots) {
      // Without a replica (the state isn't known) the machine is all there is
      const key = s.sub || s.key.includes("@") ? s.key : host(s.key);
      let spot = into.spots.find((x) => x.key === key && !x.on[i]);
      if (!spot) into.spots.push((spot = { ...s, key: into.spots.some((x) => x.key === key) ? `${key}#${into.spots.length}` : key, label: s.sub ? s.label : host(s.label), sub: "", ports: [], on: routes.map(() => null) }));
      spot.on[i] = s;
    }
  }));
  for (const spot of out.flatMap((g) => g.spots)) {
    const on = spot.on.filter((s) => !!s);
    const worst = on.reduce((a, b) => (severity[b.level] > severity[a.level] ? b : a));
    const same = on.filter((s) => s.status === worst.status).length;
    spot.level = worst.level;
    spot.icon = worst.icon;
    // Routes with checks and routes without don't make it half healthy
    spot.status = same === on.length || severity[worst.level] < 2 ? worst.status : `${worst.status} on ${same} of ${on.length} routes`;
    const addresses = on.map((s) => (s.key.includes("@") ? s.sub : s.label)).filter((a) => a && a !== "-");
    const hosts = [...new Set(addresses.map(host))];
    const ports = [...new Set(addresses.map((a) => a.slice(host(a).length)))].filter(Boolean);
    if (hosts.length === 1 && ports.length > 1) [spot.sub, spot.ports] = [hosts[0], ports];
    else spot.sub = [...new Set(addresses)].join(" ");
    if (spot.sub === spot.label) spot.sub = "";
  }
  return out;
}

// Requests, or connections, over the window; null when not measured
export const volume = (t: RouteTraffic | undefined) => (t?.measured ? (t.requests ?? t.connections) : null);

// How fast the dots move, 0 (still) to 4: in steps of ten times the traffic,
// so small changes between polls don't touch a running animation
export function speed(n: number | null, seconds: number): number {
  if (!n || seconds <= 0) return 0;
  return 1 + Math.min(3, Math.max(0, Math.floor(Math.log10((n / seconds) * 10))));
}
export const thickness = (share: number | null) => (share ? 1.5 + 5.5 * Math.min(1, share) : 1.5);

// --- Which routes the diagram of all routes shows ---

export interface Candidate { id: number | string; name: string; problem: boolean; enabled: boolean; volume: number | null }

// Broken ones, then busy ones, up to max. Those already drawn keep their
// slot, and leave only when clearly overtaken or pushed out by a broken one,
// so nothing jumps between polls.
export function pick<T extends Candidate>(all: T[], max: number, before: T["id"][] = []): T[] {
  const ranked = [...all].sort((a, b) =>
    Number(b.problem) - Number(a.problem) || (b.volume ?? 0) - (a.volume ?? 0) || Number(b.enabled) - Number(a.enabled) || a.name.localeCompare(b.name) || String(a.id).localeCompare(String(b.id)));
  if (!before.length) return ranked.slice(0, max);
  const chosen = new Set(ranked.filter((r) => r.problem).slice(0, max));
  for (const r of ranked.slice(0, Math.ceil(max * 1.5))) if (before.includes(r.id) && chosen.size < max) chosen.add(r);
  for (const r of ranked) if (chosen.size < max) chosen.add(r);
  const slots: (T | undefined)[] = before.slice(0, max).map((id) => [...chosen].find((r) => r.id === id));
  const fresh = [...chosen].filter((r) => !slots.includes(r));
  const out = slots.map((s) => s ?? fresh.shift());
  return [...out, ...fresh].filter((r): r is T => !!r);
}

// --- Where things go. Pixels: the drawing is as wide as its container ---

export interface Box { x: number; y: number; w: number; h: number }
// Below these widths it stacks from top to bottom
export const NARROW_ROUTE = 900;
// With the firewall's column, the backends need more room
export const NARROW_ROUTE_WAF = 1080;
export const NARROW_ALL = 720;

const r1 = (n: number) => Math.round(n * 10) / 10;
const mid = (b: Box) => b.y + b.h / 2;
// Left to right, from one box's side to the other's
export function across(a: Box, b: Box): string {
  const x1 = a.x + a.w, x2 = b.x, c = (x1 + x2) / 2;
  return `M${r1(x1)} ${r1(mid(a))}C${r1(c)} ${r1(mid(a))} ${r1(c)} ${r1(mid(b))} ${r1(x2)} ${r1(mid(b))}`;
}
const down = (a: Box, b: Box) => `M${r1(a.x + a.w / 2)} ${r1(a.y + a.h)}V${r1(b.y)}`;
// Out of the bottom of a, down the left margin, into b's left side
const leftLane = (a: Box, b: Box, x: number) => `M${r1(x)} ${r1(a.y + a.h)}V${r1(mid(b) - 8)}Q${r1(x)} ${r1(mid(b))} ${r1(x + 8)} ${r1(mid(b))}H${r1(b.x)}`;
// Out of a's right side, down a lane, into b's right side
const rightLane = (a: Box, b: Box, x: number) => `M${r1(a.x + a.w)} ${r1(mid(a))}H${r1(x - 6)}Q${r1(x)} ${r1(mid(a))} ${r1(x)} ${r1(mid(a) + 6)}V${r1(mid(b) - 6)}Q${r1(x)} ${r1(mid(b))} ${r1(x - 6)} ${r1(mid(b))}H${r1(b.x + b.w)}`;

const ROW = 46, HEAD = 26, PAD = 6, GAP = 12;

export interface RouteLayout {
  height: number;
  narrow: boolean;
  visitor: Box; gateway: Box; route: Box; app: Box | null;
  // The firewall between the gateway and the route, and where what it
  // stops goes: only for routes it can inspect
  waf: Box | null; stopped: Box | null;
  groups: Box[];
  spots: Box[][];
  // guard: gateway to firewall, stop: firewall to stopped; inside comes
  // into the route, from the firewall when there is one
  lines: { enter: string; guard: string; stop: string; inside: string; to: string[][]; on: string[][] };
}

// One route: visitor, gateway, firewall, route, then its backends by node,
// then the app
export function layoutRoute(width: number, sizes: number[], hasApp: boolean, hasWaf = false): RouteLayout {
  const narrow = width < (hasWaf ? NARROW_ROUTE_WAF : NARROW_ROUTE);
  const heights = sizes.map((n) => HEAD + n * ROW + PAD);
  const stack = heights.reduce((a, h) => a + h + GAP, 0) - (sizes.length ? GAP : 0);
  const place = (x: number, y: number, w: number) => {
    const gs: Box[] = [], ss: Box[][] = [];
    heights.forEach((h, i) => {
      gs.push({ x, y, w, h });
      ss.push(Array.from({ length: sizes[i] }, (_, j) => ({ x: x + PAD, y: y + HEAD + j * ROW, w: w - 2 * PAD, h: ROW - 4 })));
      y += h + GAP;
    });
    return { gs, ss };
  };
  if (narrow) {
    const lane = 22, cx = Math.min(220, width) / 2;
    const visitor = { x: width / 2 - cx, y: 0, w: cx * 2, h: 44 };
    const gateway = { x: 0, y: 70, w: width, h: 62 };
    const shift = hasWaf ? 82 : 0;
    const waf = hasWaf ? { x: 0, y: 158, w: width - 140, h: 56 } : null;
    const stopped = waf ? { x: width - 116, y: waf.y + 14, w: 116, h: 28 } : null;
    const route = { x: 0, y: 158 + shift, w: width, h: 78 };
    const { gs, ss } = place(lane, 260 + shift, width - lane * (hasApp ? 2 : 1));
    const end = 260 + shift + stack;
    const app = hasApp ? { x: 0, y: end + 24, w: width, h: 48 } : null;
    const into = (a: Box, b: Box) => `M${r1(a.x + a.w / 2)} ${r1(a.y + a.h)}V${r1(b.y)}`;
    return {
      narrow, visitor, gateway, route, app, waf, stopped, groups: gs, spots: ss, height: app ? app.y + app.h : end,
      lines: {
        enter: down(visitor, gateway),
        guard: waf ? into(gateway, waf) : "",
        stop: waf && stopped ? across(waf, stopped) : "",
        inside: waf ? into(waf, route) : down(gateway, route),
        to: ss.map((g) => g.map((b) => leftLane(route, b, 8))),
        on: app ? ss.map((g) => g.map((b) => `M${r1(b.x + b.w)} ${r1(mid(b))}H${r1(width - 16)}Q${r1(width - 8)} ${r1(mid(b))} ${r1(width - 8)} ${r1(mid(b) + 8)}V${r1(app.y)}`)) : [],
      },
    };
  }
  const height = Math.max(stack, hasWaf ? 196 : 92);
  const fixed = [96, 150, ...(hasWaf ? [128] : []), 190, ...(hasApp ? [130] : [])];
  const used = fixed.reduce((a, b) => a + b, 0);
  const n = fixed.length; // gaps between the n + 1 columns
  const wide = Math.min(320, width - used - n * 34);
  // The lines fan out from the route to the backends: that gap is twice
  // the others, so they don't climb steeply
  const gap = Math.min(150, (width - used - wide) / (n + 1));
  let x = (width - used - wide - (n + 1) * gap) / 2;
  const centred = (w: number, h: number) => { const b = { x, y: (height - h) / 2, w, h }; x += w + gap; return b; };
  const visitor = centred(96, 54), gateway = centred(150, 78);
  const waf = hasWaf ? centred(128, 70) : null;
  const route = centred(190, 92);
  x += gap;
  const stopped = waf ? { x: waf.x + 8, y: waf.y + waf.h + 34, w: waf.w - 16, h: 28 } : null;
  const { gs, ss } = place(x, (height - stack) / 2, wide);
  x += wide + gap;
  const app = hasApp ? centred(130, 58) : null;
  return {
    narrow, visitor, gateway, route, app, waf, stopped, groups: gs, spots: ss, height,
    lines: {
      enter: across(visitor, gateway),
      guard: waf ? across(gateway, waf) : "",
      stop: waf && stopped ? `M${r1(waf.x + waf.w / 2)} ${r1(waf.y + waf.h)}V${r1(stopped.y)}` : "",
      inside: across(waf ?? gateway, route),
      to: ss.map((g) => g.map((b) => across(route, b))),
      on: app ? ss.map((g) => g.map((b) => across(b, app))) : [],
    },
  };
}

// An environment with several routes: who comes in (the internet, the
// WireGuard network), one gateway with a port per route, a lane per route
// with its firewall, and the replicas they share.
export const NARROW_ENV = 820;
export const NARROW_ENV_WAF = 980;
export interface Lane { private: boolean; waf: boolean }
export interface EnvLayout {
  height: number;
  narrow: boolean;
  // Who comes in, and the lanes each has; the public ones first
  sources: { private: boolean; box: Box }[];
  gateway: Box;
  // Inside the gateway: each lane's port. Empty when narrow.
  ports: Box[];
  wafs: (Box | null)[];
  routes: Box[];
  groups: Box[];
  spots: Box[][];
  lines: { enter: string[]; guard: string[]; inside: string[]; to: string[] };
}

// links: [lane, group, spot]. Lanes come with the public ones first.
export function layoutEnv(width: number, lanes: Lane[], sizes: number[], links: [number, number, number][]): EnvLayout {
  const hasWaf = lanes.some((l) => l.waf);
  const narrow = width < (hasWaf ? NARROW_ENV_WAF : NARROW_ENV);
  const kinds = [false, true].filter((p) => lanes.some((l) => l.private === p));
  const heights = sizes.map((n) => HEAD + n * ROW + PAD);
  const stack = heights.reduce((a, h) => a + h + GAP, 0) - (sizes.length ? GAP : 0);
  const place = (x: number, y: number, w: number) => {
    const groups: Box[] = [], spots: Box[][] = [];
    heights.forEach((h, i) => {
      groups.push({ x, y, w, h });
      spots.push(Array.from({ length: sizes[i] }, (_, j) => ({ x: x + PAD, y: y + HEAD + j * ROW, w: w - 2 * PAD, h: ROW - 4 })));
      y += h + GAP;
    });
    return { groups, spots };
  };
  if (narrow) {
    const count = sizes.reduce((a, n) => a + n, 0);
    const step = Math.min(8, 48 / Math.max(1, count));
    const right = count ? 12 + count * step : 0;
    const sw = (width - 12 * (kinds.length - 1)) / kinds.length;
    const sources = kinds.map((p, i) => ({ private: p, box: { x: i * (sw + 12), y: 0, w: sw, h: 48 } }));
    const gateway = { x: 0, y: 72, w: width, h: 44 };
    const h = 66;
    const routes = lanes.map((_, i) => ({ x: 22, y: 134 + i * (h + 8), w: width - 22 - right, h }));
    const top = 134 + lanes.length * (h + 8) + 12;
    const { groups, spots } = place(22, top, width - 22 - right);
    const before = sizes.map((_, i) => sizes.slice(0, i).reduce((a, n) => a + n, 0));
    return {
      narrow, sources, gateway, ports: [], wafs: lanes.map(() => null), routes, groups, spots, height: sizes.length ? top + stack : top - 20,
      lines: {
        enter: sources.map((s) => down(s.box, gateway)),
        guard: lanes.map(() => ""),
        inside: routes.map((b) => leftLane(gateway, b, 8)),
        to: links.map(([l, g, s]) => rightLane(routes[l], spots[g][s], width - right + 12 + (before[g] + s) * step)),
      },
    };
  }
  const LANE = 58, BETWEEN = 10, APART = 22, TITLE = 40, FOOT = 8;
  // Where each lane starts: the private ones a little apart
  const tops = lanes.map((l, i) => i * (LANE + BETWEEN) + (l.private && kinds.length > 1 ? APART - BETWEEN : 0));
  const inner = tops[tops.length - 1] + LANE;
  const tall = TITLE + inner + FOOT;
  const height = Math.max(tall, stack);
  const y0 = (height - tall) / 2 + TITLE;
  const src = 104, gw = 148, fw = hasWaf ? 116 : 0;
  const n = hasWaf ? 5 : 4; // gaps, the one before the replicas counted twice
  const MIN = 28;
  // Hostnames are what gets cut short: the routes get most of the room
  const RW = 236, NW = 220;
  const spare = width - src - gw - fw - RW - NW - n * MIN;
  const gap = Math.min(96, MIN + (spare * 0.25) / n);
  const left = width - src - gw - fw - n * gap;
  const rw = Math.min(340, RW + (left - RW - NW) * 0.55);
  const nw = Math.min(330, left - rw);
  let x = (width - src - gw - fw - rw - nw - n * gap) / 2;
  const sources = kinds.map((p) => {
    const mine = tops.filter((_, i) => lanes[i].private === p);
    const centre = y0 + (mine[0] + mine[mine.length - 1] + LANE) / 2;
    return { private: p, box: { x, y: centre - 29, w: src, h: 58 } };
  });
  x += src + gap;
  const gateway = { x, y: y0 - TITLE, w: gw, h: tall };
  const ports = tops.map((t) => ({ x: gateway.x + 8, y: y0 + t + 4, w: gw - 16, h: LANE - 8 }));
  const edge = (i: number) => ({ x: gateway.x, y: y0 + tops[i], w: gw, h: LANE });
  x += gw + gap;
  const wafs = lanes.map((l, i) => (l.waf ? { x, y: y0 + tops[i], w: fw, h: LANE } : null));
  if (hasWaf) x += fw + gap;
  const routes = tops.map((t) => ({ x, y: y0 + t, w: rw, h: LANE }));
  x += rw + 2 * gap;
  const { groups, spots } = place(x, (height - stack) / 2, nw);
  return {
    narrow, sources, gateway, ports, wafs, routes, groups, spots, height,
    lines: {
      enter: sources.map((s) => across(s.box, { ...gateway, y: s.box.y, h: s.box.h })),
      guard: wafs.map((w, i) => (w ? across(edge(i), w) : "")),
      inside: routes.map((r, i) => across(wafs[i] ?? edge(i), r)),
      to: links.map(([l, g, s]) => across(routes[l], spots[g][s])),
    },
  };
}

export interface AllLayout {
  height: number;
  narrow: boolean;
  gateway: Box;
  routes: Box[];
  nodes: Box[];
  into: string[];
  // links[i] is the line of the i-th [route, node] pair
  links: string[];
}

// Every route: the gateway, rows of routes, and the nodes behind them
export function layoutAll(width: number, routes: number, nodes: number, links: [number, number][]): AllLayout {
  const narrow = width < NARROW_ALL;
  const column = (n: number, x: number, y: number, w: number, h: number, gap: number): Box[] => Array.from({ length: n }, (_, i) => ({ x, y: y + i * (h + gap), w, h }));
  const tall = (n: number, h: number, gap: number) => Math.max(0, n * (h + gap) - gap);
  if (narrow) {
    const right = nodes ? 12 + nodes * 8 : 0;
    const gateway = { x: 0, y: 0, w: width, h: 48 };
    const rs = column(routes, 22, 66, width - 22 - right, 42, 6);
    const top = 66 + tall(routes, 42, 6) + 22;
    const ns = column(nodes, 22, top, width - 22 - right, 42, 6);
    return {
      narrow, gateway, routes: rs, nodes: ns, height: nodes ? top + tall(nodes, 42, 6) : top - 22,
      into: rs.map((b) => leftLane(gateway, b, 8)),
      // The first node gets the innermost lane, so lanes don't cross its box
      links: links.map(([r, n]) => rightLane(rs[r], ns[n], width - right + 12 + n * 8)),
    };
  }
  const h1 = tall(routes, 40, 6), h2 = tall(nodes, 46, 10);
  const height = Math.max(h1, h2, 72);
  const gw = 150, nw = 200;
  const rw = Math.min(380, width - gw - nw - 2 * 56);
  const gap = Math.min(220, (width - gw - nw - rw) / 2);
  const x = (width - gw - nw - rw - 2 * gap) / 2;
  const gateway = { x, y: (height - 72) / 2, w: gw, h: 72 };
  const rs = column(routes, x + gw + gap, (height - h1) / 2, rw, 40, 6);
  const ns = column(nodes, x + gw + gap + rw + gap, (height - h2) / 2, nw, 46, 10);
  return { narrow, gateway, routes: rs, nodes: ns, height, into: rs.map((b) => across(gateway, b)), links: links.map(([r, n]) => across(rs[r], ns[n])) };
}
