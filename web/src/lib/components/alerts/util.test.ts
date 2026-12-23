import { test } from "node:test";
import assert from "node:assert/strict";
import { channelState, deliveryText, emptyForm, filterText, formError, toInput } from "./util.ts";

const delivery = (status: string, failures = 0, kind = "cert-expiry") =>
  ({ id: 1, message_id: "m", kind, title: "", status, attempts: 1, failures, created_at: "", next_attempt: "" }) as never;

test("a channel's state", () => {
  const c = { enabled: true, failing: false };
  assert.equal(channelState(c), "new");
  assert.equal(channelState({ ...c, last_delivery: delivery("sent") }), "working");
  assert.equal(channelState({ ...c, last_delivery: delivery("pending", 1) }), "retrying");
  assert.equal(channelState({ ...c, last_delivery: delivery("pending") }), "new");
  // A failed test opens no alert, but the page says so
  assert.equal(channelState({ ...c, last_delivery: delivery("failed", 1, "test") }), "failing");
  assert.equal(channelState({ ...c, failing: true, last_delivery: delivery("sent") }), "failing");
  assert.equal(channelState({ enabled: false, failing: true }), "off");
});

test("how a message is doing", () => {
  const d = (o: object) => ({ ...(delivery("pending", 2) as object), attempts: 2, next_attempt: "2027-01-01T00:04:00Z", ...o }) as never;
  const at = (iso: string) => Date.parse(iso);
  assert.equal(deliveryText(d({}), at("2027-01-01T00:00:00Z")), "Retrying · 2 attempts · next in 4m");
  assert.equal(deliveryText(d({}), at("2027-01-01T00:03:50Z")), "Retrying · 2 attempts · next in under a minute");
  assert.equal(deliveryText(d({ status: "sent", attempts: 1 })), "Sent");
  assert.equal(deliveryText(d({ status: "failed" })), "Given up on · 2 attempts");
});

test("what a channel is told about", () => {
  assert.equal(filterText({ kinds: [], min_severity: "info" }), "Everything");
  assert.equal(filterText({ kinds: ["a", "b"], min_severity: "info" }), "a, b");
  assert.equal(filterText({ kinds: ["a", "b", "c"], min_severity: "critical" }), "Critical only: 3 kinds");
});

test("the form sends secrets only when typed", () => {
  const f = { ...emptyForm(), name: " ops ", url: " https://a.example.com/x ", token: "ignored" };
  assert.deepEqual(toInput(f, false), {
    name: "ops", type: "webhook", settings: { format: "discord" }, secrets: { url: "https://a.example.com/x" }, kinds: [], min_severity: "info",
  });
  assert.deepEqual(toInput({ ...f, format: "ntfy", url: "", token: "" }, true), { name: "ops", kinds: [], min_severity: "info" });
  assert.deepEqual(toInput({ ...f, format: "ntfy", url: "", token: "", removeToken: true }, true).secrets, { token: "" });
});

test("what's missing from the form", () => {
  const f = { ...emptyForm(), name: "ops", url: "https://a.example.com/x" };
  assert.equal(formError(f, false), null);
  assert.match(formError({ ...f, name: " " }, false)!, /name/);
  assert.match(formError({ ...f, url: "" }, false)!, /URL/);
  assert.equal(formError({ ...f, url: "" }, true), null);
  assert.match(formError({ ...f, url: "a.example.com" }, true)!, /https/);
  assert.match(formError({ ...f, all: false }, false)!, /at least one/);
});
