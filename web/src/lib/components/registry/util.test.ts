import { test } from "node:test";
import assert from "node:assert/strict";
import type { RegistryImageScan, RegistryTag } from "../../api";
import { matchTags, scanParts, scanTitle, sortTags } from "./util.ts";

const tag = (o: Partial<RegistryTag>) =>
  ({ repo: "shop", tag: "1", digest: "sha256:abc", pushed_at: "2026-12-01T00:00:00Z", pushed_by: "sam", used_by: [], ...o }) as RegistryTag;
const scan = (o: Partial<RegistryImageScan>): RegistryImageScan =>
  ({ images: 1, scanned: 1, failed: 0, critical: 0, high: 0, medium: 0, low: 0, unknown: 0, exploited: 0, ...o });

test("running tags come first, then the latest", () => {
  const list = [tag({ tag: "old" }), tag({ tag: "new", pushed_at: "2026-12-09T00:00:00Z" }), tag({ tag: "live", used_by: ["shop/prod"], pushed_at: "2026-11-01T00:00:00Z" })];
  assert.deepEqual(sortTags(list).map((t) => t.tag), ["live", "new", "old"]);
});

test("search matches every word, anywhere", () => {
  const list = [tag({ tag: "1.0", used_by: ["shop/prod"] }), tag({ repo: "api", tag: "1.0" }), tag({ tag: "2.0", digest: "sha256:F00" })];
  assert.equal(matchTags(list, "  ").length, 3);
  assert.deepEqual(matchTags(list, "Shop 1.0").map((t) => t.repo), ["shop"]);
  assert.equal(matchTags(list, "f00")[0].tag, "2.0");
  assert.equal(matchTags(list, "prod")[0].tag, "1.0");
  assert.equal(matchTags(list, "nothing").length, 0);
});

test("a scan in a few words, worst first", () => {
  const text = (s?: RegistryImageScan) => scanParts(s).map((p) => p.text);
  assert.deepEqual(text(scan({ exploited: 1, critical: 2, high: 9 })), ["1 exploited", "2 critical"]);
  assert.deepEqual(text(scan({ high: 27, medium: 14 })), ["27 high"]);
  assert.deepEqual(text(scan({ medium: 3, low: 1 })), ["4 minor"]);
  assert.deepEqual(text(scan({})), ["None found"]);
  assert.deepEqual(text(scan({ scanned: 0 })), ["Not scanned yet"]);
  assert.deepEqual(text(scan({ scanned: 0, failed: 1 })), ["Couldn't be scanned"]);
  // An older scan still counts when the last one failed, and the tooltip says so
  assert.deepEqual(text(scan({ high: 1, failed: 1 })), ["1 high"]);
  assert.match(scanTitle(scan({ high: 1, failed: 1, error: "disk full" })), /disk full/);
});
