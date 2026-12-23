import { test } from "node:test";
import assert from "node:assert/strict";
import { channelLabel, channelState, channelTarget, deliveryText, emptyForm, everyText, filterText, formError, heartbeatError, heartbeatState, toInput } from "./util.ts";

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

const saved = { type: "webhook", settings: { format: "json", host: "https://a.example.com" }, secrets_set: ["url"], kinds: [] } as never;

test("what's missing from the form", () => {
  const f = { ...emptyForm(), name: "ops", url: "https://a.example.com/x" };
  assert.equal(formError(f), null);
  assert.match(formError({ ...f, name: " " })!, /name/);
  assert.match(formError({ ...f, url: "" })!, /URL/);
  assert.equal(formError({ ...f, url: "" }, saved), null);
  assert.match(formError({ ...f, url: "a.example.com" }, saved)!, /https/);
  assert.match(formError({ ...f, all: false })!, /at least one/);
});

const mail = {
  name: "team", type: "email", kinds: [], min_severity: "info", secrets_set: ["password"],
  settings: { host: "smtp.example.com", port: "587", security: "starttls", from: "d@example.com", to: "a@example.com, b@example.com", username: "d" },
} as never;

test("an email channel's form", () => {
  const f = emptyForm(mail);
  assert.equal(f.format, "email");
  assert.equal(formError(f, mail), null);
  assert.equal(toInput(f, true).secrets, undefined);
  // The password isn't sent to another server or port
  assert.match(formError({ ...f, host: "other.example.com" }, mail)!, /password again/);
  assert.match(formError({ ...f, port: "2525" }, mail)!, /password again/);
  assert.equal(formError({ ...f, port: "" }, mail), null);
  assert.equal(formError({ ...f, host: "other.example.com", password: "p" }, mail), null);
  assert.match(formError(f)!, /needs a password/);
  assert.match(formError({ ...f, username: "", password: "p" })!, /needs a username/);
  assert.match(formError({ ...f, to: " " })!, /write to/);
  assert.equal(formError({ ...f, username: "" }), null);
  assert.deepEqual(toInput({ ...f, port: "", security: "tls", password: "p" }, false), {
    name: "team", type: "email", kinds: [], min_severity: "info", secrets: { password: "p" },
    settings: { to: "a@example.com, b@example.com", from: "d@example.com", host: "smtp.example.com", port: "465", security: "tls", username: "d" },
  });
  // Unencrypted, nobody signs in
  const none = toInput({ ...f, security: "none", password: "p" }, true);
  assert.equal(none.settings!.username, "");
  assert.equal(none.secrets, undefined);
  assert.equal(channelLabel(mail), "Email");
  assert.equal(channelTarget(mail), "a@example.com, b@example.com");
});

test("the heartbeat", () => {
  const on = { on: true, failing: false };
  assert.equal(heartbeatState({ on: false, failing: false }), "off");
  assert.equal(heartbeatState(on), "new");
  assert.equal(heartbeatState({ ...on, last_success: "x" }), "working");
  assert.equal(heartbeatState({ ...on, last_success: "x", failures: 1 }), "retrying");
  assert.equal(heartbeatState({ ...on, failures: 3, failing: true }), "failing");
  assert.deepEqual([1, 5, 60, 90, 120].map(everyText), ["every minute", "every 5 minutes", "every hour", "every 90 minutes", "every 2 hours"]);
  assert.match(heartbeatError("", 5, false)!, /URL/);
  assert.equal(heartbeatError("", 5, true), null);
  assert.match(heartbeatError("m.example.com", 5, true)!, /https/);
  assert.match(heartbeatError("", null, true)!, /1440/);
});
