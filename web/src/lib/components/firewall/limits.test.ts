import { test } from "node:test";
import assert from "node:assert/strict";
import { describeLimit, fromRows, newRow, seconds, signInRow, toRows } from "./limits.ts";

test("reads Go's durations", () => {
  assert.equal(seconds("1m0s"), 60);
  assert.equal(seconds("1h30m0s"), 5400);
  assert.equal(seconds("24h0m0s"), 86400);
  assert.equal(seconds("500ms"), 0.5);
  assert.ok(Number.isNaN(seconds("soon")));
});

test("limits survive the form", () => {
  const limits = [
    { path: "/login", methods: ["POST"], requests: 10, per: "1m0s", mode: "block" as const },
    { requests: 300, per: "1m30s", mode: "detect" as const },
    { path: "/api", methods: ["GET", "PUT"], requests: 5, per: "24h0m0s", mode: "off" as const },
  ];
  const back = fromRows(toRows(limits));
  assert.ok(Array.isArray(back));
  assert.deepEqual(back.map((l) => ({ ...l, per: seconds(l.per) })), limits.map((l) => ({ ...l, per: seconds(l.per) })));
});

test("the preset is the server's", () => {
  assert.deepEqual(fromRows([signInRow()]), [{ path: "/login", methods: ["POST"], requests: 10, per: "1m", mode: "block" }]);
});

test("says what's wrong", () => {
  assert.match(fromRows([{ ...newRow(), path: "login" }]) as string, /start with \//);
  assert.match(fromRows([{ ...newRow(), requests: "0" }]) as string, /number of requests/);
  assert.match(fromRows([{ ...newRow(), requests: "" }]) as string, /number of requests/);
  assert.match(fromRows([{ ...newRow(), per: "25", unit: "h" }]) as string, /24 hours/);
  assert.match(fromRows([{ ...newRow(), per: "" }]) as string, /1 second/);
});

test("in words", () => {
  assert.equal(describeLimit({ path: "/login", methods: ["POST"], requests: 10, per: "1m0s", mode: "block" }), "POST /login: 10 a minute");
  assert.equal(describeLimit({ requests: 5000, per: "1h0m0s", mode: "block" }), "every path: 5,000 an hour");
  assert.equal(describeLimit({ path: "/api", requests: 5, per: "1m30s", mode: "block" }), "/api: 5 in 90 seconds");
});
