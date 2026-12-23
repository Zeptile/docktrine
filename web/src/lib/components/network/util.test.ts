import { test } from "node:test";
import assert from "node:assert/strict";
import type { NetworkMember, Server } from "../../api";
import { nodeHref, nodeRows } from "./util.ts";

const member = (over: Partial<NetworkMember>): NetworkMember => ({
  id: 1, kind: "node", address: "10.88.0.2", status: "up", intermittent: false, rx_bytes: 0, tx_bytes: 0, created_at: "", ...over,
});
const server = (name: string, isolated = true): Server => ({ name, host: "", isolated });

test("a node is one row, on the network or not", () => {
  const rows = nodeRows(
    [member({ kind: "gateway" }), member({ kind: "docktrine" }), member({ server: "a" }), member({ server: "hidden" })],
    [server("a"), server("off")],
  );
  assert.deepEqual(rows.map((r) => [r.name, !!r.member, !!r.server]), [["a", true, true], ["hidden", true, false], ["off", false, true]]);
});

test("trouble comes first", () => {
  const rows = nodeRows([member({ server: "a" }), member({ server: "b", status: "stale" }), member({ server: "c", status: "down" }), member({ server: "d", status: "asleep" })], []);
  assert.deepEqual(rows.map((r) => r.name), ["c", "b", "a", "d"]);
});

test("a node's address survives odd names", () => {
  assert.equal(nodeHref("a/b"), "#/network/nodes/a%2Fb");
});
