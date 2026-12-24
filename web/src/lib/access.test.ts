import { test } from "node:test";
import assert from "node:assert/strict";
import type { Grant, Permission, PermissionInfo, Scope } from "./api";
import { canAnywhere, contains, effective, expand, permissionGroups, preview, sourcesOf } from "./access.ts";

const info = (id: Permission, group: string, applies: string, global_only = false): PermissionInfo => ({ id, group, label: id, description: "", applies, global_only });
const catalog = [
  info("apps.view", "Apps", "env"),
  info("apps.deploy", "Apps", "env"),
  info("servers.view", "Nodes", "server"),
  info("registry.pull", "Registry", "app"),
  info("routes.view", "Load balancer", "", true),
  info("network.view", "Network", "", true),
];
const everywhere: Scope = { kind: "global" };
const app = (a: string): Scope => ({ kind: "app", app: a });
const env = (a: string, e: string): Scope => ({ kind: "env", app: a, env: e });
const node = (s: string): Scope => ({ kind: "server", server: s });
const grant = (role: string, scope: Scope, permissions: Permission[], team?: string): Grant => ({ role, scope, permissions, team });
const ids = (l: PermissionInfo[]) => l.map((p) => p.id);

test("a grant on an app shows no databases", () => {
  const holds = (scope: Scope) => canAnywhere({ all: false, grants: [grant("deployer", scope, ["apps.view", "databases.view"])] }, "databases.view");
  assert.deepEqual([everywhere, node("a"), { kind: "db", database: "shop-db" } as Scope, app("shop"), env("shop", "prod")].map(holds), [true, true, true, false, false]);
  assert.ok(canAnywhere({ all: false, grants: [grant("deployer", app("shop"), ["apps.view"])] }, "apps.view"));
});

test("which scopes cover others", () => {
  assert.ok(contains(everywhere, node("a")));
  assert.ok(contains(app("shop"), env("shop", "prod")));
  assert.ok(contains(env("shop", "prod"), env("shop", "prod")));
  assert.ok(!contains(env("shop", "prod"), app("shop")));
  assert.ok(!contains(app("shop"), app("docs")));
  assert.ok(!contains(app("shop"), node("shop")));
  // What runs on the node changes, so neither covers the other
  assert.ok(!contains(node("a"), app("shop")));
  assert.ok(!contains(app("shop"), everywhere));
});

test("says which grants each permission comes from", () => {
  const grants = [
    grant("deployer", app("shop"), ["apps.view", "apps.deploy", "servers.view", "network.view"], "shop"),
    grant("releases", env("shop", "prod"), ["apps.view", "apps.deploy"]),
    grant("viewer", node("eu-1"), ["apps.view", "servers.view"]),
  ];
  const at = (id: Permission) => sourcesOf(grants, catalog.find((p) => p.id === id)!).map((s) => `${s.role}${s.team ? "/" + s.team : ""}`);
  // The app covers its environment
  assert.deepEqual(at("apps.deploy"), ["deployer/shop"]);
  assert.deepEqual(at("apps.view"), ["deployer/shop", "viewer"]);
  // An app grant gives no node, and nothing global-only
  assert.deepEqual(at("servers.view"), ["viewer"]);
  assert.deepEqual(at("network.view"), []);

  const all = effective([...grants, grant("auditor", everywhere, ["apps.view", "routes.view"])], catalog);
  assert.deepEqual(all.map((g) => [g.name, g.held.map((h) => [ids(h.permissions), h.sources.map((s) => s.role)])]), [
    ["Apps", [[["apps.view"], ["auditor"]], [["apps.deploy"], ["deployer"]]]],
    ["Nodes", [[["servers.view"], ["viewer"]]]],
    ["Load balancer", [[["routes.view"], ["auditor"]]]],
  ]);
});

test("permissions from the same grants are listed together", () => {
  const [apps] = effective([grant("deployer", everywhere, ["apps.view", "apps.deploy"])], catalog);
  assert.equal(apps.held.length, 1);
  assert.deepEqual(ids(apps.held[0].permissions), ["apps.view", "apps.deploy"]);
});

test("shows what a grant would add", () => {
  const role: Permission[] = ["apps.view", "apps.deploy", "servers.view", "network.view"];
  const viewer = [grant("viewer", everywhere, ["apps.view"])];
  let p = preview(viewer, role, app("shop"), catalog);
  assert.deepEqual([ids(p.adds), ids(p.already), ids(p.inert)], [["apps.deploy"], ["apps.view"], ["servers.view", "network.view"]]);
  p = preview(viewer, role, everywhere, catalog);
  assert.deepEqual([ids(p.adds), ids(p.already), ids(p.inert)], [["apps.deploy", "servers.view", "network.view"], ["apps.view"], []]);
  // A narrower grant doesn't count as having it already
  p = preview([grant("viewer", env("shop", "prod"), ["apps.view"])], ["apps.view"], app("shop"), catalog);
  assert.deepEqual(ids(p.adds), ["apps.view"]);
});

test("groups and what comes with a permission", () => {
  assert.deepEqual(permissionGroups(catalog).filter((g) => g.globalOnly).map((g) => g.name), ["Load balancer", "Network"]);
  assert.deepEqual(expand(["routes.manage"]), ["routes.manage", "routes.view"]);
  assert.deepEqual(expand(["routes.view", "routes.manage"]), ["routes.view", "routes.manage"]);
});
