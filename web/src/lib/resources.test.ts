import test from "node:test";
import assert from "node:assert/strict";
import { cpuCount, cpuShare, describeLimits, fromResources, limitProblems, memoryShare, memorySize, tidyMemory, toResources } from "./resources.ts";

const row = (memory = "", cpus = "", service = "") => ({ service, memory, cpus });

test("memory as people type it", () => {
  for (const [typed, want] of [["512", "512MB"], ["512mb", "512MB"], ["2 g", "2GB"], ["1.5GiB", "1.5GB"], ["6291457b", "6291457B"], ["512ib", null], ["lots", null], ["-1", null]] as const)
    assert.equal(tidyMemory(typed), want, typed);
});

test("an app of one container", () => {
  assert.equal(toResources([row()], false), undefined);
  assert.deepEqual(toResources([row("512", "1.5")], false), { memory: "512MB", cpus: 1.5 });
  assert.deepEqual(fromResources(undefined, false), [row()]);
  assert.deepEqual(toResources(fromResources({ memory: "1GB" }, false), false), { memory: "1GB" });
});

test("a stack", () => {
  const r = { services: { web: { memory: "1GB" }, db: { cpus: 2 } } };
  assert.deepEqual(fromResources(r, true).map((x) => x.service), ["db", "web"]);
  assert.deepEqual(toResources(fromResources(r, true), true), r);
  assert.equal(toResources([], true), undefined);
});

test("problems", () => {
  assert.deepEqual(limitProblems([row()], false), []);
  assert.deepEqual(limitProblems([row("512", "0.5")], false), []);
  assert.deepEqual(limitProblems([row("6291457B", "4096")], false), []);
  for (const bad of [row("5MB"), row("6291455B"), row("x"), row("", "Infinity"), row("", "1e309"), row("", "4097"), row("", "0"), row("", "-1"), row("", "x")]) assert.equal(limitProblems([bad], false).length, 1, JSON.stringify(bad));
  assert.match(limitProblems([row("", "", "web")], true)[0], /remove its line/);
  assert.match(limitProblems([row("1GB")], true)[0], /Pick the service/);
  assert.match(limitProblems([row("1GB", "", "web"), row("", "1", "web")], true)[0], /two lines/);
  assert.deepEqual(limitProblems([row("", "")], true), []);
});

test("how it reads", () => {
  assert.equal(describeLimits({ memory: "1GB", cpus: 1 }), "1GB, 1 CPU");
  assert.deepEqual([0, 1.5 * 2 ** 20, 210.4 * 2 ** 20, 2 ** 30, 1.5 * 2 ** 30].map(memorySize), ["0 MB", "1.5 MB", "210 MB", "1 GB", "1.5 GB"]);
  assert.deepEqual([0, 0.034, 1.5, 12].map(cpuCount), ["0", "0.03", "1.5", "12"]);
  assert.equal(memoryShare({ id: "a", memory_limit_bytes: 100, cpu_limit: 0, memory_bytes: 50 }), 0.5);
  assert.equal(memoryShare({ id: "a", memory_limit_bytes: 0, cpu_limit: 0, memory_bytes: 50 }), undefined);
  assert.equal(cpuShare({ id: "a", memory_limit_bytes: 0, cpu_limit: 2 }), undefined);
});
