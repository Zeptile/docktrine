import { test } from "node:test";
import assert from "node:assert/strict";
import type { AppLink, LinkDecision } from "../../api";
import { decisionText, linkActions, liftLabel, portsText, serviceName, stateText, unusedDecisions } from "./util.ts";

const shop = { app: "shop", environment: "prod" };
const db = { app: "db", environment: "prod" };
const link = (over: Partial<AppLink> = {}): AppLink => ({
  consumer: shop, provider: db, state: "allowed", in_file: true, ports: [{ port: 5432, protocol: "tcp", allowed: true }], ...over,
});
const decision = (over: Partial<LinkDecision> = {}): LinkDecision => ({ consumer: shop, provider: db, revoked: false, by: "ana", at: "", ...over });

test("names a service as consumers reach it", () => {
  assert.equal(serviceName(db), "prod.db.internal");
});

test("says why a link is pending", () => {
  assert.equal(stateText(link({ state: "pending", reason: "no_provider" })), "pending: db/prod doesn't exist");
  assert.equal(stateText(link({ state: "pending", reason: "no_service" })), "pending: db/prod has no private services");
  assert.equal(stateText(link({ state: "pending", reason: "not_allowed", in_file: false })), "pending: db/prod doesn't allow it yet");
  assert.equal(stateText(link({ in_file: false, decision: decision() })), "allowed, granted live");
  assert.equal(stateText(link()), "allowed");
  assert.equal(stateText(link({ state: "revoked", decision: decision({ revoked: true }) })), "revoked");
});

test("offers what applies to each state", () => {
  assert.deepEqual(linkActions(link()), ["revoke"]);
  assert.deepEqual(linkActions(link({ state: "pending", reason: "not_allowed", in_file: false })), ["approve", "revoke"]);
  assert.deepEqual(linkActions(link({ state: "pending", reason: "no_provider" })), []);
  assert.deepEqual(linkActions(link({ state: "pending", reason: "no_service" })), ["revoke"]);
  assert.deepEqual(linkActions(link({ state: "revoked", decision: decision({ revoked: true }) })), ["lift"]);
  assert.deepEqual(linkActions(link({ in_file: false, decision: decision() })), ["revoke", "lift"]);
  assert.equal(liftLabel(decision({ revoked: true })), "Lift revocation");
  assert.equal(liftLabel(decision()), "Take back grant");
});

test("says who decided and how broadly", () => {
  assert.equal(decisionText(decision({ revoked: true }), shop), "Revoked by ana");
  assert.equal(decisionText(decision({ consumer: { app: "shop", environment: "*" } }), shop), "Granted by ana for shop/*");
});

test("finds decisions no link uses", () => {
  const used = decision();
  const waiting = decision({ consumer: { app: "blog", environment: "*" } });
  assert.deepEqual(unusedDecisions([used, waiting], [link({ decision: used })]), [waiting]);
});

test("marks ports an allowed link can't open", () => {
  const l = link({ ports: [{ port: 5432, protocol: "tcp", allowed: true }, { port: 9187, protocol: "tcp", allowed: false }] });
  assert.equal(portsText(l), "5432/tcp, 9187/tcp (not allowed)");
});
