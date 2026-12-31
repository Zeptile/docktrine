import assert from "node:assert/strict";
import { test } from "node:test";
import type { SystemNotice } from "./api";
import { initial, next, type Phase } from "./notice.ts";

// Docktrine stops at second 60
const off: SystemNotice = { updating: false, started_at: "old" };
const on: SystemNotice = { updating: true, started_at: "old", stops_at: new Date(60_000).toISOString() };
const newOn: SystemNotice = { ...on, started_at: "new" };
const newOff: SystemNotice = { ...off, started_at: "new" };

type Look = [second: number, answer: SystemNotice | null];

function run(...looks: Look[]): Phase[] {
  let s = initial;
  return looks.map(([second, answer]) => {
    s = next(s, answer, second * 1000);
    return s.phase;
  });
}

test("an update, from the notice to the new release", () => {
  assert.deepEqual(run([0, off], [5, on], [61, null], [90, null], [120, newOn], [123, newOff]), [
    "quiet", "soon", "down", "down", "down", "back",
  ]);
});

test("a failed look before the time to stop blocks nothing", () => {
  assert.deepEqual(run([5, on], [8, null], [11, on]), ["soon", "soon", "soon"]);
});

test("a failed look while a deploy ends gives the page back", () => {
  assert.deepEqual(run([5, on], [70, null], [73, on]), ["soon", "down", "soon"]);
});

test("an update that was called off reloads nothing", () => {
  assert.deepEqual(run([5, on], [8, off]), ["soon", "quiet"]);
  assert.deepEqual(run([5, on], [70, null], [73, off]), ["soon", "down", "quiet"]);
});

test("a tab that slept through the update", () => {
  assert.deepEqual(run([5, on], [900, newOff]), ["soon", "back"]);
});

test("a computer whose clock is behind", () => {
  const misses = Array.from({ length: 10 }, (): Look => [-590, null]);
  assert.deepEqual(run([-600, on], ...misses).slice(-2), ["soon", "down"]);
});

test("a lost connection, or a restart nobody announced, isn't an update", () => {
  assert.deepEqual(run([0, off], [3, null], [6, off], [9, newOff]), ["quiet", "quiet", "quiet", "quiet"]);
});
