import { test } from "node:test";
import assert from "node:assert/strict";
import type { RouteSuggestions, WAFEventCount } from "../../api.ts";
import { itemOf, likely, loadAll, noFile, reload, section, snippet, type Loaded } from "./suggestions.ts";

const view = (route_id: number, n = 0) => ({ route_id, route_name: `r${route_id}`, likely: n }) as RouteSuggestions;
const answer = (status: number, message: string) => Object.assign(new Error(message), { status });
const counts = (...ids: string[]) => ids.map((key) => ({ key, route_name: `r${key}` }) as WAFEventCount);

test("judges each route with something refused once, and one that fails doesn't hide the rest", async () => {
  const asked: number[] = [];
  const l = await loadAll({
    counts: async (by, f) => ({ by, groups: f.action === "blocked" ? counts("1", "2", "") : counts("2", "3", "4") }),
    suggestions: async (id) => {
      asked.push(id);
      // A route that was deleted since, and one that can't be judged
      if (id === 3) throw answer(404, "route not found");
      if (id === 4) throw answer(500, "database is locked");
      return view(id, id);
    },
  });
  assert.deepEqual(asked, [1, 2, 3, 4]);
  assert.deepEqual(l.views.map((v) => v.route_id), [1, 2]);
  assert.deepEqual(l.failed, [{ name: "r4", error: "database is locked" }]);
  assert.equal(likely(l), 3);
});

test("nothing likely is no count, not a 0", () => {
  assert.equal(likely(null), undefined);
  assert.equal(likely({ views: [view(1)], failed: [] }), undefined);
});

test("one route judged again keeps its place, or is among those that failed", async () => {
  const l: Loaded = { views: [view(1, 1), view(2, 1), view(3, 1)], failed: [] };
  const after = await reload({ suggestions: async () => view(2) }, l, l.views[1]);
  assert.deepEqual(after.views.map((v) => [v.route_id, v.likely]), [[1, 1], [2, 0], [3, 1]]);
  const failed = await reload({ suggestions: async () => { throw new Error("fetch failed"); } }, l, l.views[1]);
  assert.deepEqual(failed.views.map((v) => v.route_id), [1, 3]);
  assert.deepEqual(failed.failed, [{ name: "r2", error: "the server didn't answer" }]);
});

test("the lines for docktrine.yaml are the CLI's", () => {
  assert.equal(snippet([
    { message: "Method is not allowed\n by policy", exclusion: { rule: 911100, path: "/api/bookings/" } },
    { message: "unclear", exclusion: null },
    { message: "", exclusion: { rule: 920420, path: "/caf\u00e9: a#b" } },
    { message: "x".repeat(200), exclusion: { rule: 1 } },
  ]), `http:
  firewall:
    exclusions:
      # Method is not allowed by policy
      - { rule: 911100, path: /api/bookings/ }
      - { rule: 920420, path: "/caf\u00e9: a#b" }
      # ${"x".repeat(119)}\u2026
      - { rule: 1 }`);
});

test("where it goes, and how it's addressed", () => {
  assert.equal(section("preview-fix-1"), "preview");
  assert.equal(section("production"), "production");
  assert.equal(itemOf(3, { rule: 943110, path: "/a:b" }), "3:943110:/a:b");
  assert.equal(noFile({ origin: "ui" }), true);
  assert.equal(noFile({}), false);
});
