// The Links tab's facts and geometry, without any drawing: one app in the
// centre, those it's linked to around it, everything else further out. A managed database is a node too:
// its name alone, which has no slash, where an app's is app/environment.
import type { AppLink, DatabaseLink, LinkDecision, LinksView } from "../../api";
import { awaitsApproval, decisionText, pendingReason, ref, unusedDecisions } from "./util.ts";

export type Level = "ok" | "warn" | "bad" | "none";

// A link, to an app or a managed database, or a decision no link uses yet
export interface Tie {
  key: string;
  from: string;
  to: string;
  link?: AppLink;
  decision?: LinkDecision;
  db?: DatabaseLink;
  level: Level;
  word: string;
  note: string;
  ports: string;
}

const list = (ports: AppLink["ports"]) => ports.map((p) => `${p.port}/${p.protocol}`).join(", ");

export function ties(view: LinksView): Tie[] {
  const looks = { allowed: ["ok", "Allowed"], pending: ["warn", "Pending"], revoked: ["bad", "Revoked"] } as const;
  const out = view.links.map((l): Tie => {
    const refused = l.state === "allowed" ? l.ports.filter((p) => !p.allowed) : [];
    const [level, word] = looks[l.state];
    const note = [refused.length ? `But not ${list(refused)}` : "", l.state === "pending" ? pendingReason(l) : "", l.decision ? decisionText(l.decision, l.consumer) : ""];
    return { key: `${ref(l.consumer)}>${ref(l.provider)}`, from: ref(l.consumer), to: ref(l.provider), link: l, level, word, note: note.filter(Boolean).join(". "), ports: list(l.ports) };
  });
  for (const d of unusedDecisions(view.decisions, view.links)) {
    const key = `${ref(d.consumer)}>${ref(d.provider)}`;
    if (out.some((t) => t.key === key)) continue;
    out.push({ key, from: ref(d.consumer), to: ref(d.provider), decision: d, level: d.revoked ? "bad" : "none", word: d.revoked ? "Revoked" : "Allowed, not used yet", note: decisionText(d), ports: "" });
  }
  for (const l of view.databases) {
    const look = databaseLooks[l.state];
    if (look) out.push({ key: `${ref(l)}>${l.database}`, from: ref(l), to: l.database, db: l, level: look[0], word: look[1], note: look[2], ports: "" });
  }
  return out;
}

// Unlinked ones aren't shown: only their data is left, on the database's page
const databaseLooks: Record<DatabaseLink["state"], [Level, string, string] | null> = {
  pending: ["warn", "Pending", "A deploy asked for it"],
  approved: ["none", "Allowed for previews", "Each preview gets its own when it's deployed"],
  linking: ["warn", "Linking", ""],
  linked: ["ok", "Linked", ""],
  unlinking: ["warn", "Unlinking", ""],
  unlinked: null,
};

export const isDatabase = (node: string) => !node.includes("/");
// Someone has to approve it
export const waits = (t: Tie) => t.db?.state === "pending" || (!!t.link && awaitsApproval(t.link));
// Whether connections get through
export const isOpen = (t: Tie) => t.level === "ok";

export const appsOf = (ts: Tie[]) => [...new Set(ts.flatMap((t) => [t.from, t.to]))].sort((a, b) => a.localeCompare(b));

// Where to start: what waits for approval, or else the app with most links
export function start(ts: Tie[]): string {
  const asks = ts.find(waits);
  if (asks) return asks.to;
  const count = (a: string) => ts.filter((t) => t.from === a || t.to === a).length;
  return appsOf(ts).sort((a, b) => count(b) - count(a))[0] ?? "";
}

export interface Place {
  x: number;
  y: number;
  // The disc's radius
  r: number;
  ring: "centre" | "near" | "far";
  // Which side of the disc its name is on: away from the lines
  name: "above" | "below";
}
export interface Path { tie: Tie; d: string; x: number; y: number }
export interface Orbit {
  height: number;
  cx: number;
  cy: number;
  // The far apps' ring, [rx, ry]. None goes through the gears
  ring?: [number, number];
  places: Record<string, Place>;
  paths: Path[];
  // Apps with no room in the picture
  more: string[];
}

export const NARROW = 620;
// Wide enough for the far ring's names beside the near ones'
export const FAR = 940;
const STEP = 90, FAR_STEP = 62;

export function layoutOrbit(width: number, me: string, ts: Tie[]): Orbit {
  const near = ts.filter((t) => t.from === me || t.to === me);
  const into = [...new Set(near.filter((t) => t.to === me && t.from !== me).map((t) => t.from))];
  const out = [...new Set(near.filter((t) => t.from === me && t.to !== me).map((t) => t.to))].filter((a) => !into.includes(a));
  // Those linked to a neighbour come first: they're the next step
  const next = new Set(ts.filter((t) => [...into, ...out].some((a) => t.from === a || t.to === a)).flatMap((t) => [t.from, t.to]));
  const rest = appsOf(ts).filter((a) => a !== me && !into.includes(a) && !out.includes(a)).sort((a, b) => Number(next.has(b)) - Number(next.has(a)) || a.localeCompare(b));
  const places: Record<string, Place> = {};
  let height: number, cx = width / 2, cy: number, ring: [number, number] | undefined, more = rest;

  if (width < NARROW) {
    // Rows of three: those that open it above, those it opens below
    const row = 118, rows = (n: number) => Math.ceil(n / 3);
    const top = rows(into.length) * row, r = 57;
    cy = top + (into.length ? 34 : 4) + r;
    height = cy + r + (out.length ? 34 : 4) + rows(out.length) * row;
    const put = (ids: string[], y: (row: number) => number, name: Place["name"]) => ids.forEach((id, i) => {
      const k = Math.floor(i / 3), inRow = Math.min(3, ids.length - k * 3);
      places[id] = { x: (width * ((i % 3) + 0.5)) / inRow, y: y(k), r: 29, ring: "near", name };
    });
    put(into, (k) => top - k * row - 40, "above");
    put(out, (k) => height - (rows(out.length) - 1 - k) * row - 64, "below");
    places[me] = { x: cx, y: cy, r, ring: "centre", name: "below" };
  } else {
    const tallest = Math.max(into.length, out.length);
    height = Math.max(430, tallest * STEP + 40);
    cy = height / 2;
    const rx = width * 0.25, ry = height / 2 - 55;
    // Even steps down the ring, so names never touch however many there are
    const side = (ids: string[], sign: number, a: number, b: number, step: number, r: number, ring: Place["ring"]) => ids.forEach((id, i) => {
      const dy = (i - (ids.length - 1) / 2) * step;
      places[id] = { x: cx + sign * a * Math.sqrt(Math.max(0, 1 - (dy / b) ** 2)), y: cy + dy, r, ring, name: dy < -20 ? "above" : "below" };
    });
    const spread = (n: number) => (n > 1 ? Math.min(130, Math.max(STEP, (2 * ry * 0.92) / (n - 1))) : STEP);
    side(into, -1, rx, ry * 1.12, spread(into.length), 33, "near");
    side(out, 1, rx, ry * 1.12, spread(out.length), 33, "near");
    places[me] = { x: cx, y: cy, r: 65, ring: "centre", name: "below" };
    if (width >= FAR) {
      const room = Math.floor((height - 40) / FAR_STEP), shown = rest.slice(0, room * 2), half = Math.ceil(shown.length / 2);
      const frx = width / 2 - 72, fry = height * 0.75;
      if (shown.length) ring = [frx, fry];
      const far = (n: number) => (n > 1 ? Math.min(150, Math.max(FAR_STEP, (height - 90) / (n - 1))) : FAR_STEP);
      side(shown.slice(0, half), -1, frx, fry, far(half), 9, "far");
      side(shown.slice(half), 1, frx, fry, far(shown.length - half), 9, "far");
      more = rest.slice(room * 2);
    }
  }

  const paths = near.filter((t) => places[t.from] && places[t.to] && t.from !== t.to).map((tie): Path => {
    const a = places[tie.from], b = places[tie.to], far = Math.hypot(b.x - a.x, b.y - a.y) || 1;
    const ux = (b.x - a.x) / far, uy = (b.y - a.y) / far;
    // Two apps that open each other: a line each, side by side
    const apart = ts.some((o) => o.from === tie.to && o.to === tie.from) ? 17 : 0;
    const at = (p: Place, s: number) => ({ x: p.x + s * ux * Math.sqrt(p.r ** 2 - apart ** 2) - uy * apart, y: p.y + s * uy * Math.sqrt(p.r ** 2 - apart ** 2) + ux * apart });
    const safe = apart < Math.min(a.r, b.r);
    const p = safe ? at(a, 1) : a, q = safe ? at(b, -1) : b;
    // The sign: halfway, or on phones close to its own app
    const len = Math.hypot(q.x - p.x, q.y - p.y) || 1;
    const t = width < NARROW ? (tie.to === me ? Math.min(0.5, 22 / len) : 1 - Math.min(0.5, 22 / len)) : 0.5;
    const n = (v: number) => Math.round(v * 10) / 10;
    return { tie, d: `M${n(p.x)} ${n(p.y)}L${n(q.x)} ${n(q.y)}`, x: n(p.x + (q.x - p.x) * t), y: n(p.y + (q.y - p.y) * t) };
  });
  return { height, cx, cy, ring, places, paths, more };
}

// A gear's outline around 0,0: flat teeth, slightly narrower at the tip
export function gear(r: number, teeth: number, depth: number): string {
  const at = (rad: number, t: number) => `${(rad * Math.cos(t)).toFixed(2)} ${(rad * Math.sin(t)).toFixed(2)}`;
  const step = (2 * Math.PI) / teeth, root = r - depth;
  const tooth = (t: number) => `${at(root, t)}A${root} ${root} 0 0 1 ${at(root, t + step * 0.46)}L${at(r, t + step * 0.56)}A${r} ${r} 0 0 1 ${at(r, t + step * 0.9)}L${at(root, t + step)}`;
  return `M${Array.from({ length: teeth }, (_, i) => tooth(i * step)).join("L")}Z`;
}

// What a database has in place of a gear's teeth: a smooth edge
export const disc = (r: number) => `M${r} 0A${r} ${r} 0 1 1 ${-r} 0A${r} ${r} 0 1 1 ${r} 0Z`;

// The address of the whole picture, and of one node in the centre
export const ALL_HREF = "#/network/links";
export const linksHref = (app: string) => `#/network/links/${app.split("/").map(encodeURIComponent).join("/")}`;
