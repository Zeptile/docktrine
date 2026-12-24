// npm test (Node's own runner; it strips the types)
import { test } from "node:test";
import assert from "node:assert/strict";
import type { BackendState } from "$lib/api";
import { describe, shares, groups, speed, thickness, pick, merge, layoutRoute, layoutEnv, layoutAll, volume, type Box } from "./diagram.ts";

const b = (o: Partial<BackendState>): BackendState => ({ address: "10.0.0.1:80", state: "healthy", takes_traffic: true, in_flight: 0, requests: 0, errors_5xx: 0, ...o });
const rep = (ordinal: number, o = {}) => ({ ordinal, state: "running", node_status: "up", ...o });

test("tells the states apart", () => {
  const say = (o: Partial<BackendState>) => describe(b(o)).status;
  assert.equal(say({}), "healthy");
  assert.equal(say({ state: "not_checked" }), "not checked");
  assert.equal(say({ takes_traffic: false }), "standby, healthy");
  assert.equal(say({ state: "draining", takes_traffic: false }), "draining");
  assert.equal(say({ state: "unhealthy", takes_traffic: false }), "failing");
  assert.equal(say({ state: "unhealthy", takes_traffic: true }), "failing, tried anyway");
  assert.equal(say({ state: "unknown", takes_traffic: null }), "unknown");
  const gone = { address: undefined, state: "unknown" as const, takes_traffic: false };
  assert.equal(say({ ...gone, replica: rep(1, { lost: true }) }), "lost");
  assert.equal(say({ ...gone, replica: rep(1, { lost: true, node_status: "asleep" }) }), "asleep");
  assert.equal(say({ ...gone, replica: rep(1, { state: "starting" }) }), "starting");
});

test("backups are told apart from standbys, and come last", () => {
  const say = (o: Partial<BackendState>) => { const d = describe(b({ backup: true, ...o })); return [d.icon, d.status]; };
  assert.deepEqual(say({ takes_traffic: false }), ["backup", "backup, healthy"]);
  assert.deepEqual(say({ takes_traffic: false, state: "not_checked" }), ["backup", "backup, not checked"]);
  assert.deepEqual(say({ takes_traffic: true }), ["ok", "backup in use, healthy"]);
  assert.deepEqual(say({ takes_traffic: false, state: "unhealthy" }), ["failing", "backup, failing"]);
  assert.deepEqual(say({ takes_traffic: null, state: "not_checked" }), ["unchecked", "backup, not checked"]);
  // An image without the policy
  assert.deepEqual(say({ takes_traffic: false, state: "unknown" }), ["unknown", "backup, not used"]);
  const gs = groups([b({ address: "c", backup: true, node: "n1", takes_traffic: false }), b({ address: "a", node: "n1" }), b({ address: "b", node: "n2", takes_traffic: null })]);
  assert.deepEqual(gs.map((g) => [g.key, g.backup, g.spots.map((s) => [s.label, s.takes])]), [["main@n1", false, [["a", true]]], ["main@n2", false, [["b", null]]], ["backup@n1", true, [["c", false]]]]);
});

test("traffic goes to the ones that take it", () => {
  assert.deepEqual(shares([b({ requests: 30 }), b({ requests: 10 })]), [0.75, 0.25]);
  // Just failed: it still has requests from the last 5 minutes
  assert.deepEqual(shares([b({ requests: 90, state: "unhealthy", takes_traffic: false }), b({ requests: 30 }), b({ requests: 30 })]), [0, 0.5, 0.5]);
  // The standby just took over and has answered nothing yet
  assert.deepEqual(shares([b({ requests: 90, takes_traffic: false }), b({ requests: 0 })]), [0, 1]);
  assert.deepEqual(shares([b({ requests: null }), b({ takes_traffic: null })]), [null, null]);
});

test("a lost replica keeps its place", () => {
  const up = [1, 2, 3].map((n) => b({ node: `n${n}`, replica: rep(n) }));
  const lost = [up[0], up[2], b({ node: "n2", address: undefined, takes_traffic: false, state: "unknown", replica: rep(2, { lost: true, node_status: "down" }) })];
  const keys = (x: BackendState[]) => groups(x).flatMap((g) => g.spots.map((s) => s.key));
  assert.deepEqual(keys(lost), keys(up));
  assert.equal(groups(lost)[1].note, "down");
  const same = keys([b({}), b({})]);
  assert.equal(new Set(same).size, 2);
});

test("routes to the same replica share its box", () => {
  const at = (port: number, o: Partial<BackendState> = {}) => groups([b({ address: `10.0.0.1:${port}`, node: "n1", replica: rep(1), ...o })]);
  const [g, ...more] = merge([at(80), at(4001), at(4002, { address: undefined, state: "unknown", takes_traffic: false, replica: rep(1, { lost: true }) })]);
  assert.equal(more.length, 0);
  assert.equal(g.spots.length, 1);
  assert.deepEqual([g.spots[0].sub, g.spots[0].ports], ["10.0.0.1", [":80", ":4001"]]);
  assert.equal(merge([at(80)])[0].spots[0].sub, "10.0.0.1:80");
  assert.equal(merge([at(80), at(81, { state: "not_checked" })])[0].spots[0].status, "healthy");
  assert.equal(g.spots[0].status, "lost on 1 of 3 routes");
  assert.equal(g.spots[0].level, "bad");
  assert.deepEqual(merge([at(80), at(81)])[0].spots[0].status, "healthy");
  // Before the gateway answers there are only addresses: still one box
  const plain = (port: number) => groups([b({ address: `10.0.0.1:${port}`, state: "unknown", takes_traffic: null })]);
  const early = merge([plain(80), plain(81)]);
  assert.deepEqual(early.flatMap((x) => x.spots.map((s) => [s.label, s.sub, s.ports])), [["10.0.0.1", "", [":80", ":81"]]]);
  // Another replica, and a route that isn't on it
  const two = merge([at(80), groups([b({ address: "10.0.0.2:80", node: "n2", replica: rep(2) })])]);
  assert.deepEqual(two.map((x) => x.spots[0].on.map((s) => !!s)), [[true, false], [false, true]]);
});

test("stands still without measured traffic", () => {
  const none = { measured: false, seconds: 300, requests: null, errors_4xx: null, errors_5xx: null, p50_ms: null, p95_ms: null, connections: null };
  assert.equal(volume(none), null);
  assert.equal(volume({ ...none, measured: true, connections: 4 }), 4);
  assert.equal(speed(null, 300), 0);
  assert.equal(speed(0, 300), 0);
  assert.equal(speed(1, 300), 1);
  assert.equal(speed(30_000, 300), 4);
  assert.equal(speed(10, 0), 0);
  assert.equal(thickness(0), thickness(null));
  assert.ok(thickness(1) > thickness(0.3));
});

const c = (id: number, volume: number | null = 0, problem = false) => ({ id, name: `r${id}`, problem, enabled: true, volume });
const ids = (x: { id: number }[]) => x.map((r) => r.id);

test("broken first, then busy, and they stay put", () => {
  const all = [c(1), c(2, 50), c(3, 100), c(4, null, true), c(5, 10)];
  assert.deepEqual(ids(pick(all, 3)), [4, 3, 2]);
  // 2 overtakes 3: no swap
  assert.deepEqual(ids(pick([c(1), c(2, 200), c(3, 100), c(4, null, true), c(5, 10)], 3, [4, 3, 2])), [4, 3, 2]);
  // 1 breaks: it takes the quietest one's slot, the others don't move
  assert.deepEqual(ids(pick([c(1, 0, true), c(2, 50), c(3, 100), c(4, null, true), c(5, 10)], 3, [4, 3, 2])), [4, 3, 1]);
  // 3 is gone (a filter)
  assert.deepEqual(ids(pick([c(2, 50), c(4, null, true)], 3, [4, 3, 2])), [4, 2]);
  assert.equal(pick(Array.from({ length: 200 }, (_, i) => c(i, i)), 8).length, 8);
});

const clash = (a: Box, z: Box) => a.x < z.x + z.w && z.x < a.x + a.w && a.y < z.y + z.h && z.y < a.y + a.h;
function tidy(boxes: Box[], width: number, height: number) {
  boxes.forEach((a, i) => {
    assert.ok(a.w > 60 && a.x >= -0.1 && a.x + a.w <= width + 0.1 && a.y >= -0.1 && a.y + a.h <= height + 0.1, `out of ${width}x${height}: ${JSON.stringify(a)}`);
    for (const z of boxes.slice(i + 1)) assert.ok(!clash(a, z), `overlap at ${width}: ${JSON.stringify([a, z])}`);
  });
}

test("nothing overlaps or leaves the drawing, at any width", () => {
  for (let w = 260; w <= 1800; w += 20) {
    for (const sizes of [[], [1], [1, 1, 1], [4, 1, 2]]) {
      for (const app of [true, false]) {
        for (const waf of [false, true]) {
          const l = layoutRoute(w, sizes, app, waf);
          tidy([l.visitor, l.gateway, l.route, ...l.groups, ...(l.app ? [l.app] : []), ...(l.waf && l.stopped ? [l.waf, l.stopped] : [])], w, l.height);
          tidy(l.spots.flat(), w, l.height);
          assert.equal(!!l.waf, waf);
          if (waf) assert.ok(l.lines.guard && l.lines.stop && !/NaN|undefined/.test(l.lines.guard + l.lines.stop), `firewall lines at ${w}`);
        }
      }
    }
    for (const sizes of [[], [1], [1, 1], [4, 1, 2]]) {
      for (const lanes of ["pp", "pv", "Pv", "Ppvv", "vv", "PPpppvvv"]) {
        const ls = [...lanes].map((c) => ({ private: c === "v", waf: c === "P" }));
        const links = sizes.flatMap((n, g) => Array.from({ length: n }, (_, s) => ls.map((_, i): [number, number, number] => [i, g, s])).flat());
        const l = layoutEnv(w, ls, sizes, links);
        tidy([...l.sources.map((s) => s.box), l.gateway, ...l.wafs.filter((x) => !!x), ...l.routes, ...l.groups], w, l.height);
        tidy([...l.spots.flat(), ...l.ports], w, l.height);
        assert.equal(l.lines.to.length, links.length);
        assert.ok(!/NaN|undefined/.test(Object.values(l.lines).flat().join()));
      }
    }
    for (const [r, n] of [[0, 0], [1, 1], [9, 3], [2, 9]]) {
      const l = layoutAll(w, r, n, r && n ? [[r - 1, n - 1]] : []);
      tidy([l.gateway, ...l.routes, ...l.nodes], w, l.height);
      assert.ok(!/NaN|undefined/.test([...l.into, ...l.links].join()));
    }
  }
});
