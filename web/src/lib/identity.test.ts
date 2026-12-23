import { test } from "node:test";
import assert from "node:assert/strict";
import { get } from "svelte/store";
import { cancelIdentity, confirmIdentity, identityRequest } from "./identity.ts";

test("requests refused at the same time ask once", async () => {
  const first = confirmIdentity("one");
  const second = confirmIdentity("two");
  assert.equal(get(identityRequest)?.reason, "one");
  get(identityRequest)!.done(true);
  assert.deepEqual(await Promise.all([first, second]), [true, true]);
  assert.equal(get(identityRequest), null);
});

test("a later one asks again, and can be cancelled", async () => {
  const later = confirmIdentity("three");
  assert.equal(get(identityRequest)?.reason, "three");
  cancelIdentity();
  assert.equal(await later, false);
  cancelIdentity();
});
