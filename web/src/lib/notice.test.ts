import assert from "node:assert/strict";
import { test } from "node:test";
import { next, type Phase } from "./notice.ts";

const on = { updating: true };
const off = { updating: false };

function run(...answers: ({ updating: boolean } | null)[]): Phase[] {
  let phase: Phase = "quiet";
  return answers.map((a) => (phase = next(phase, a)));
}

test("an update, from the notice to the new release", () => {
  assert.deepEqual(run(off, on, on, null, null, on, off), ["quiet", "soon", "soon", "down", "down", "down", "back"]);
});

test("an update that was called off reloads nothing", () => {
  assert.deepEqual(run(on, off), ["soon", "quiet"]);
});

test("a lost connection isn't an update", () => {
  assert.deepEqual(run(off, null, off), ["quiet", "quiet", "quiet"]);
});
