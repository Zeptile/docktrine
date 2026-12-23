import { test } from "node:test";
import assert from "node:assert/strict";
import { deviceName, explain, fromBytes, isAddress, toBytes } from "./passkeys.ts";

test("bytes go to base64url and back", () => {
  const bytes = Uint8Array.from([0, 251, 255, 254, 62, 63, 1]);
  const text = fromBytes(bytes.buffer);
  assert.match(text, /^[\w-]+$/);
  assert.deepEqual(toBytes(text), bytes);
  assert.equal(fromBytes(toBytes("AA").buffer), "AA");
});

test("passkeys need a hostname", () => {
  assert.ok(isAddress("192.0.2.1") && isAddress("[2001:db8::1]"));
  assert.ok(!isAddress("docktrine.example.com") && !isAddress("localhost"));
});

test("names the device", () => {
  assert.equal(deviceName("Mozilla/5.0 (iPhone; CPU iPhone OS 19_0 like Mac OS X)"), "iPhone");
  assert.equal(deviceName("Mozilla/5.0 (Linux; Android 16)"), "Android phone");
  assert.equal(deviceName("curl"), "Passkey");
});

test("says why the prompt failed", () => {
  assert.match(explain("NotAllowedError"), /closed/);
  assert.match(explain("InvalidStateError"), /already has/);
  assert.match(explain("Whatever"), /couldn't/);
});
