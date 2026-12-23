import { test } from "node:test";
import assert from "node:assert/strict";
import { layoutConstellation, sky, starLines } from "./constellation.ts";
import { NARROW, type Tie } from "./orbit.ts";

const names = (n: number) => Array.from({ length: n }, (_, i) => `app${i}/p`);
// A few hubs, some chains, and a pair on its own
const web = (n: number) => names(n).slice(1).map((a, i): [string, string] => [a, `app${i % 4 ? (i % 3) : Math.floor(i / 2)}/p`]);

for (const width of [310, NARROW, 940, 1130]) for (const n of [2, 8, 60, 200]) {
  test(`${n} apps at ${width}px all fit without touching`, () => {
    const c = layoutConstellation(width, names(n), web(n)), all = Object.entries(c.stars);
    assert.equal(all.length, n);
    const boxes = all.map(([id, s]) => ({ id, l: s.x - c.name / 2, r: s.x + c.name / 2, t: s.y - s.r, b: s.y + s.r + 21 }));
    boxes.forEach((a, i) => {
      assert(a.l >= 0 && a.r <= width && a.t >= 0 && a.b <= c.height, `${a.id} is outside: ${JSON.stringify(a)} of ${c.height}`);
      for (const b of boxes.slice(i + 1)) assert(a.r <= b.l || b.r <= a.l || a.b <= b.t || b.b <= a.t, `${a.id} touches ${b.id}`);
    });
  });
}

test("the same links give the same picture", () => assert.deepEqual(layoutConstellation(1100, names(30), web(30)), layoutConstellation(1100, names(30), web(30))));

test("linked apps are closer than others", () => {
  const { stars } = layoutConstellation(1100, names(20), web(20)), far = (a: string, b: string) => Math.hypot(stars[a].x - stars[b].x, stars[a].y - stars[b].y);
  const mean = (ps: [string, string][]) => ps.reduce((s, [a, b]) => s + far(a, b), 0) / ps.length;
  assert(mean(web(20)) < 0.7 * mean(names(20).flatMap((a, i) => names(20).slice(i + 1).map((b): [string, string] => [a, b]))));
});

test("two apps that open each other get a sign each", () => {
  const map = layoutConstellation(1100, ["a/p", "b/p"], [["a/p", "b/p"], ["b/p", "a/p"]]), tie = (from: string, to: string) => ({ key: `${from}>${to}`, from, to }) as Tie;
  const [p, q] = starLines(map, [tie("a/p", "b/p"), tie("b/p", "a/p")]);
  assert(Math.hypot(p.x - q.x, p.y - q.y) >= 20);
});

test("the rings are around one app and reach every corner", () => {
  const map = layoutConstellation(1100, names(8), web(8)), s = sky(map, 1100, "app0/p"), [rx, ry] = s.rings[s.rings.length - 1];
  assert.deepEqual([s.x, s.y], [map.stars["app0/p"].x, map.stars["app0/p"].y]);
  for (const [x, y] of [[0, 0], [1100, 0], [0, map.height], [1100, map.height]]) assert(((x - s.x) / rx) ** 2 + ((y - s.y) / ry) ** 2 <= 1.0001);
});
