// Every app and link in one picture. Apps sit in the cells of a loose grid,
// so names never touch, and move between cells until the lines are short and
// cross little. The same links always give the same picture.
import { NARROW, type Tie } from "./orbit.ts";

export interface Star { x: number; y: number; r: number; links: number }
export interface Constellation { height: number; stars: Record<string, Star>; name: number }
type Point = { x: number; y: number };

// Up to this many apps get large gears and roomy rows
export const FEW = 25;
// Past this many apps, untangling the lines takes too long
const UNTANGLE = 90;

// A steady pseudo-random number from 0 to 1
const noise = (n: number) => { const s = Math.sin(n * 127.1 + 11.7) * 43758.5453; return s - Math.floor(s); };

const side = (a: Point, b: Point, c: Point) => (b.x - a.x) * (c.y - a.y) - (b.y - a.y) * (c.x - a.x);
const cross = (a: Point, b: Point, c: Point, d: Point) => side(a, b, c) * side(a, b, d) < 0 && side(c, d, a) * side(c, d, b) < 0;
// Whether a line passes through an app
function through(p: Point, a: Point, b: Point, NEAR: number) {
  if (p.x < Math.min(a.x, b.x) - NEAR || p.x > Math.max(a.x, b.x) + NEAR || p.y < Math.min(a.y, b.y) - NEAR || p.y > Math.max(a.y, b.y) + NEAR) return false;
  const dx = b.x - a.x, dy = b.y - a.y, t = Math.max(0, Math.min(1, ((p.x - a.x) * dx + (p.y - a.y) * dy) / (dx * dx + dy * dy || 1)));
  return (p.x - a.x - t * dx) ** 2 + (p.y - a.y - t * dy) ** 2 < NEAR * NEAR;
}

export function layoutConstellation(width: number, apps: string[], links: [string, string][]): Constellation {
  const large = apps.length <= FEW, R = large ? 20 : 14, HUB = large ? 25 : 19, ROW = 2 * HUB + (large ? 50 : 42), NEAR = R + 5, NAME = large ? 165 : 130;
  const n = apps.length, narrow = width < NARROW, wanted = Math.ceil(n * (narrow ? 1.25 : !large ? 1.4 : 1.8));
  const cols = narrow ? 3 : Math.min(Math.floor(width / (NAME + 20)), Math.max(3, Math.ceil(Math.sqrt(wanted * 1.6))));
  // Every other row is shifted by half a cell, and so has one less
  const pair = 2 * cols - 1, rows = Math.max(2, Math.floor(wanted / pair) * 2 + (wanted % pair === 0 ? 0 : wanted % pair > cols ? 2 : 1));
  const tall = Math.max(narrow ? 300 : 430, rows * ROW + 10), cw = width / cols, ch = tall / rows, name = Math.min(NAME, cw - 10);
  // Off the grid a little, as far as the cell allows
  const jx = Math.min(34, (cw - name) / 2 - 2), jy = Math.min(26, (ch - 2 * HUB - 24) / 2);
  const slots: Point[] = Array.from({ length: rows }, (_, k) => Array.from({ length: cols - (k % 2) }, (_, i) => ({
    x: cw * (i + 0.5 + (k % 2) / 2) + (noise(k * 31 + i) * 2 - 1) * jx, y: ch * (k + 0.5) - 9 + (noise(k * 31 + i + 500) * 2 - 1) * jy,
  }))).flat();

  const at = new Map(apps.map((a, i) => [a, i]));
  const edges = [...new Set(links.filter(([a, b]) => a !== b).map(([a, b]) => [at.get(a)!, at.get(b)!].sort((p, q) => p - q).join()))].map((e) => e.split(",").map(Number) as [number, number]);
  const mine = apps.map((_, i) => edges.filter((e) => e.includes(i)));
  const other = (e: [number, number], i: number) => (e[0] === i ? e[1] : e[0]);

  // The busiest first, each followed by those it's linked to
  const order: number[] = [], seen = new Set<number>();
  for (const root of apps.map((_, i) => i).sort((a, b) => mine[b].length - mine[a].length || a - b)) {
    if (seen.has(root)) continue;
    seen.add(root);
    for (let k = order.push(root) - 1; k < order.length; k++) for (const e of mine[order[k]]) { const o = other(e, order[k]); if (!seen.has(o)) { seen.add(o); order.push(o); } }
  }

  const slot: number[] = apps.map(() => -1), holds: number[] = slots.map(() => -1);
  const pos = (i: number) => slots[slot[i]], middle = { x: width / 2, y: tall / 2 };
  const pull = (i: number) => 0.4 * (((pos(i).x - middle.x) / width) ** 2 + ((pos(i).y - middle.y) / tall) ** 2);
  const long = (e: [number, number]) => (slot[e[0]] < 0 || slot[e[1]] < 0 ? 0 : ((pos(e[0]).x - pos(e[1]).x) / cw) ** 2 + ((pos(e[0]).y - pos(e[1]).y) / ch) ** 2);
  const put = (i: number, s: number) => { slot[i] = s; if (s >= 0) holds[s] = i; };
  for (const i of order) {
    let best = -1, least = Infinity;
    holds.forEach((h, s) => {
      if (h >= 0) return;
      slot[i] = s;
      const c = pull(i) + mine[i].reduce((sum, e) => sum + long(e), 0);
      if (c < least) [best, least] = [s, c];
    });
    put(i, best);
  }

  const untangle = n <= UNTANGLE;
  // Stops early once it's no better than `least`
  const cost = (moved: number[], least = Infinity) => {
    const i = moved[0], j = moved[1] ?? -1;
    let c = pull(i) + (j < 0 ? 0 : pull(j));
    for (const e of mine[i]) c += long(e);
    if (j >= 0) for (const e of mine[j]) if (other(e, j) !== i) c += long(e);
    if (!untangle || c >= least) return c;
    for (const e of edges) {
      const a = pos(e[0]), b = pos(e[1]);
      if (e[0] === i || e[1] === i || e[0] === j || e[1] === j) {
        for (const o of edges) if (o !== e && cross(a, b, pos(o[0]), pos(o[1]))) c += 1.5;
        for (let k = 0; k < n; k++) if (k !== e[0] && k !== e[1] && through(pos(k), a, b, NEAR)) c += 4;
      } else {
        if (through(pos(i), a, b, NEAR)) c += 4;
        if (j >= 0 && through(pos(j), a, b, NEAR)) c += 4;
      }
      if (c >= least) return c;
    }
    return c;
  };
  for (let pass = 0, better = true; better && pass < (n > 60 ? 2 : 5); pass++) {
    better = false;
    for (const i of order) for (let s = 0, alone = -1; s < slots.length; s++) {
      const from = slot[i], j = holds[s];
      if (s === from) continue;
      const moved = j < 0 ? [i] : [i, j];
      if (j < 0 && alone < 0) alone = cost(moved);
      const before = j < 0 ? alone : cost(moved);
      holds[from] = -1;
      put(i, s);
      if (j >= 0) put(j, from);
      if (cost(moved, before - 1e-6) < before - 1e-6) { better = true; alone = -1; continue; }
      holds[s] = -1;
      put(i, from);
      if (j >= 0) put(j, s);
    }
  }

  // Spread what's used over the whole width, and leave out empty rows
  const radius = (i: number) => (mine[i].length >= 4 ? HUB : R);
  const span = (v: number[]) => { const lo = Math.min(...v), hi = Math.max(...v); return { mid: (lo + hi) / 2, size: hi - lo || 1 }; };
  const sx = span(apps.map((_, i) => pos(i).x)), sy = span(apps.map((_, i) => pos(i).y));
  const kx = Math.max(1, Math.min(1.7, (width - name - 4) / sx.size)), height = Math.max(narrow ? 220 : 430, sy.size + 2 * HUB + 40);
  const ky = Math.max(1, Math.min(1.7, (height - 2 * HUB - 40) / sy.size));
  const stars = Object.fromEntries(apps.map((a, i): [string, Star] => [a, { x: width / 2 + (pos(i).x - sx.mid) * kx, y: height / 2 - 9 + (pos(i).y - sy.mid) * ky, r: radius(i), links: mine[i].length }]));
  return { height, stars, name };
}

// Small stars for behind either view, the same ones every time
export const dust = (width: number, height: number) =>
  Array.from({ length: Math.min(260, Math.round((width * height) / 6500)) }, (_, i) => ({ x: noise(i + 900) * width, y: noise(i + 2900) * height, r: 0.6 + noise(i + 4900) ** 3 * 1.3 }));

// The constellation's rings: around one app out to the farthest corner, wider
// than tall like the orbit's
export function sky(map: Constellation, width: number, me: string) {
  const c = map.stars[me] ?? { x: width / 2, y: map.height / 2 }, flat = 0.62, step = width < NARROW ? 85 : 150;
  const far = Math.hypot(Math.max(c.x, width - c.x), Math.max(c.y, map.height - c.y) / flat);
  const rings = Array.from({ length: Math.ceil(far / step) }, (_, i): [number, number] => [(i + 1) * step, (i + 1) * step * flat]);
  return { x: c.x, y: c.y, rings };
}

export interface Line { tie: Tie; d: string; x: number; y: number; end: Point; turn: number; open: boolean }

// Each link's line between two gears: its sign goes halfway or
// where it covers no name, its arrow at the end
export function starLines(map: Constellation, ties: Tie[]): Line[] {
  const stars = Object.values(map.stars);
  // Whether a sign there would cover an app or its name
  const covers = (x: number, y: number) => stars.some((s) => Math.hypot(s.x - x, s.y - y) < s.r + 12 || (Math.abs(s.x - x) < map.name / 2 + 11 && y > s.y + s.r - 8 && y < s.y + s.r + 32));
  return ties.filter((t) => t.from !== t.to && map.stars[t.from] && map.stars[t.to]).map((tie) => {
    const a = map.stars[tie.from], b = map.stars[tie.to], len = Math.hypot(b.x - a.x, b.y - a.y) || 1, ux = (b.x - a.x) / len, uy = (b.y - a.y) / len;
    // Two apps that open each other: a line each, far enough apart for their signs
    const apart = ties.some((o) => o.from === tie.to && o.to === tie.from) ? 11 : 0;
    const at = (p: Star, s: number) => { const r = Math.sqrt((p.r + 2) ** 2 - apart ** 2); return { x: p.x + s * ux * r - uy * apart, y: p.y + s * uy * r + ux * apart }; };
    const p = at(a, 1), q = at(b, -1);
    const on = (t: number) => ({ x: p.x + (q.x - p.x) * t, y: p.y + (q.y - p.y) * t });
    const sign = [0.5, 0.42, 0.58, 0.34, 0.66, 0.26, 0.74].map(on).find((s) => !covers(s.x, s.y)) ?? on(0.5);
    return { tie, d: `M${p.x} ${p.y}L${q.x} ${q.y}`, ...sign, end: { x: q.x - ux * 3, y: q.y - uy * 3 }, turn: (Math.atan2(uy, ux) * 180) / Math.PI, open: tie.link?.state === "allowed" };
  });
}
