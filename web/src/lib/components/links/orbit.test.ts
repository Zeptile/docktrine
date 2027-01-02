import { test } from "node:test";
import assert from "node:assert/strict";
import type { AppLink, DatabaseLink, LinkDecision } from "../../api";
import { appsOf, FAR, isDatabase, isOpen, layoutOrbit, linksHref, NARROW, start, ties, waits } from "./orbit.ts";

const r = (s: string) => ({ app: s.split("/")[0], environment: s.split("/")[1] });
const link = (from: string, to: string, over: Partial<AppLink> = {}): AppLink => ({
  consumer: r(from), provider: r(to), state: "allowed", in_file: true, ports: [{ port: 80, protocol: "tcp", allowed: true }], ...over,
});
const view = (links: AppLink[], decisions: LinkDecision[] = [], databases: DatabaseLink[] = []) => ({ links, decisions, databases });
const dbLink = (from: string, database: string, state: DatabaseLink["state"]): DatabaseLink => ({ ...r(from), database, state, secret: "DATABASE_URL", at: "" });

// What an app takes on screen: its disc with its name over or under it
function box(p: ReturnType<typeof layoutOrbit>["places"][string], width: number) {
  const w = p.ring === "centre" ? p.r : p.ring === "far" ? 62 : width < NARROW ? Math.min(52, width / 6 - 2) : 80, name = p.ring === "centre" ? 0 : 24;
  return { l: p.x - w, r: p.x + w, t: p.y - p.r - (p.name === "above" ? name : 0), b: p.y + p.r + (p.name === "below" ? name : 0) };
}

for (const width of [310, NARROW - 1, NARROW, FAR - 1, FAR, 1130]) {
  for (const [into, out, rest] of [[1, 0, 0], [3, 1, 2], [0, 4, 9], [9, 7, 40]]) {
    test(`${into} in, ${out} out and ${rest} others at ${width}px don't touch`, () => {
      const ts = ties(view([
        ...Array.from({ length: into }, (_, i) => link(`in${i}/p`, "me/p")),
        ...Array.from({ length: out }, (_, i) => link("me/p", `out${i}/p`)),
        ...Array.from({ length: rest }, (_, i) => link(`far${i}/p`, `far${(i + 1) % rest}/p`)),
      ]));
      const o = layoutOrbit(width, "me/p", ts), boxes = Object.entries(o.places).map(([id, p]) => ({ id, ...box(p, width) }));
      assert.equal(boxes.length + o.more.length, appsOf(ts).length);
      boxes.forEach((a, i) => {
        assert(a.l >= 0 && a.r <= width && a.t >= 0 && a.b <= o.height, `${a.id} is outside: ${JSON.stringify(a)} of ${o.height}`);
        for (const b of boxes.slice(i + 1)) assert(a.r <= b.l || b.r <= a.l || a.b <= b.t || b.b <= a.t, `${a.id} touches ${b.id}`);
      });
    });
  }
}

test("two apps that open each other get a line each", () => {
  const o = layoutOrbit(1100, "a/p", ties(view([link("a/p", "b/p"), link("b/p", "a/p")])));
  assert.equal(Object.keys(o.places).length, 2);
  const [p, q] = o.paths;
  assert(Math.hypot(p.x - q.x, p.y - q.y) >= 30);
});

test("starts where something waits, or at the busiest app", () => {
  const some = [link("a/p", "hub/p"), link("b/p", "hub/p"), link("c/p", "d/p", { state: "pending", reason: "not_allowed" })];
  assert.equal(start(ties(view(some))), "d/p");
  assert.equal(start(ties(view(some.slice(0, 2)))), "hub/p");
  assert.equal(start([]), "");
});

test("shows ports an allowed link can't open, and grants nobody uses", () => {
  const grant = { consumer: r("shop/*"), provider: r("db/p"), revoked: false, by: "ana", at: "" };
  const [l, d] = ties(view([link("a/p", "db/p", { ports: [{ port: 1, protocol: "tcp", allowed: true }, { port: 2, protocol: "udp", allowed: false }] })], [grant]));
  assert.equal(l.note, "But not 2/udp");
  assert.deepEqual([d.from, d.level, d.word, d.note], ["shop/*", "none", "Allowed, not used yet", "Granted by ana"]);
});

test("an app's address", () => assert.equal(linksHref("my app/p"), "#/network/links/my%20app/p"));

test("databases are nodes of their own, without the links that ended", () => {
  const ts = ties(view([link("a/p", "b/p")], [], [dbLink("a/p", "main-db", "linked"), dbLink("b/p", "main-db", "pending"), dbLink("a/preview", "main-db", "approved"), dbLink("c/p", "main-db", "unlinked")]));
  assert.deepEqual(appsOf(ts), ["a/p", "a/preview", "b/p", "main-db"]);
  assert.deepEqual(appsOf(ts).filter(isDatabase), ["main-db"]);
  assert.deepEqual(ts.slice(1).map((t) => [t.key, t.level, isOpen(t), waits(t)]), [
    ["a/p>main-db", "ok", true, false], ["b/p>main-db", "warn", false, true], ["a/preview>main-db", "none", false, false],
  ]);
  assert.equal(start(ts), "main-db");
  assert.equal(linksHref("main-db"), "#/network/links/main-db");
});

test("only the centre's own links are drawn, and no ring meets a gear", () => {
  const o = layoutOrbit(1100, "a/p", ties(view([link("a/p", "b/p"), link("b/p", "c/p"), link("d/p", "a/p")])));
  assert.deepEqual(o.paths.map((p) => p.tie.key), ["a/p>b/p", "d/p>a/p"]);
  assert.equal(o.places["c/p"].ring, "far");
  const [rx, ry] = o.ring!;
  for (const p of Object.values(o.places).filter((p) => p.ring !== "far")) for (let t = 0; t < 360; t++) {
    const a = (t * Math.PI) / 180;
    assert(Math.hypot(o.cx + rx * Math.cos(a) - p.x, o.cy + ry * Math.sin(a) - p.y) > p.r + 10);
  }
});
