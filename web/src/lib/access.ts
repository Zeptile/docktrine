// The browser's copy of internal/access: whether to offer an action. The
// API decides for real; these only keep buttons people can't use out of
// the way.
import type { AccessSet, Grant, Permission, PermissionInfo, Scope } from "./api";

// What each kind of scope can reach, by what a permission applies to. A
// server (node) scope covers its environments and containers, not registry
// images; an app scope covers no node; an environment scope covers only
// its environment and containers; a db scope only its managed database. Mirrors access.AppliesAt.
const reaches: Record<string, string[]> = {
  server: ["env", "container", "server", "database"],
  app: ["env", "container", "app"],
  env: ["env", "container"],
  db: ["database"],
};

// Whether a permission does anything in a grant on this kind of scope
export function appliesAt(p: PermissionInfo, kind: string | undefined): boolean {
  if (!kind || kind === "global") return true;
  if (p.global_only) return false;
  return (reaches[kind] ?? []).includes(p.applies);
}

export interface Resource {
  server?: string;
  app?: string;
  env?: string;
  database?: string;
}

// The same as GlobalOnly in internal/access; TestWebKnowsThePermissions
// (cmd/api) fails when they differ
const globalOnly = new Set<Permission>(["users.manage", "keys.manage", "audit.view", "import.run", "dashboard.view", "alerts.manage", "docktrine.update", "storage.view", "storage.manage", "routes.view", "routes.manage", "network.route", "network.view", "network.manage"]);

function isGlobal(s: Scope) {
  return s.kind === "global" || !s.kind;
}

function has(g: Grant, p: Permission) {
  if (!isGlobal(g.scope) && globalOnly.has(p)) return false;
  return g.permissions.includes(p);
}

export function covers(s: Scope, r: Resource): boolean {
  switch (s.kind) {
    case "server":
      return !!r.server && r.server === s.server;
    case "app":
      return !!r.app && r.app === s.app;
    case "env":
      return !!r.app && r.app === s.app && r.env === s.env;
    case "db":
      return !!r.database && r.database === s.database;
    default:
      return true;
  }
}

export function can(set: AccessSet | undefined, p: Permission, r: Resource): boolean {
  if (!set) return false;
  return set.all || set.grants.some((g) => has(g, p) && covers(g.scope, r));
}

export function canGlobally(set: AccessSet | undefined, p: Permission): boolean {
  if (!set) return false;
  return set.all || set.grants.some((g) => isGlobal(g.scope) && has(g, p));
}

export function canAnywhere(set: AccessSet | undefined, p: Permission): boolean {
  if (!set) return false;
  // A deployer of one app holds databases.view there, where it does nothing
  const counts = (s: Scope) => isGlobal(s) || !p.startsWith("databases.") || reaches[s.kind].includes("database");
  return set.all || set.grants.some((g) => has(g, p) && counts(g.scope));
}

export function scopeString(s: Scope): string {
  switch (s.kind) {
    case "server":
      return `server:${s.server}`;
    case "app":
      return `app:${s.app}`;
    case "env":
      return `env:${s.app}/${s.env}`;
    case "db":
      return `db:${s.database}`;
  }
  return "*";
}

// How a scope reads in a sentence: "everywhere", "on server eu-1"
export function scopeLabel(s: Scope): string {
  switch (s.kind) {
    case "server":
      return `node ${s.server}`;
    case "app":
      return `app ${s.app}`;
    case "env":
      return `${s.app}/${s.env}`;
    case "db":
      return `database ${s.database}`;
  }
  return "everywhere";
}

// How a scope reads after a verb: "everywhere", "on app shop"
export function scopePhrase(s: Scope): string {
  return isGlobal(s) ? "everywhere" : `on ${scopeLabel(s)}`;
}

export interface PermissionGroup {
  name: string;
  items: PermissionInfo[];
  // Its permissions only count in a grant made everywhere
  globalOnly: boolean;
}

// The catalog's groups, in its order
export const permissionGroups = (catalog: PermissionInfo[]): PermissionGroup[] => {
  const groups: PermissionGroup[] = [];
  for (const p of catalog) {
    let g = groups.find((x) => x.name === p.group);
    if (!g) groups.push((g = { name: p.group, items: [], globalOnly: true }));
    g.items.push(p);
    g.globalOnly &&= p.global_only;
  }
  return groups;
};

// Permissions that come with another, as access.Expand adds them (checked
// by TestWebKnowsThePermissions)
export const implied: Partial<Record<Permission, Permission[]>> = { "routes.manage": ["routes.view"], "storage.manage": ["storage.view"] };

export const expand = (perms: Permission[]): Permission[] => [...new Set(perms.flatMap((p) => [p, ...(implied[p] ?? [])]))];

// Permissions that do nothing without another
export const needs: Partial<Record<Permission, Permission>> = { "network.route": "routes.manage" };

// What makes a grant everywhere worth a second look: each reaches past one
// app, into the machines, the traffic or other people's access
const powerful = new Set<Permission>([
  "apps.deploy_host", "containers.create", "containers.shell", "databases.console", "servers.manage", "routes.manage", "network.manage",
  "storage.manage", "users.manage", "keys.manage", "import.run", "docktrine.update",
]);
export const isPowerful = (p: Permission) => powerful.has(p);

// Whether a covers everything b does
export function contains(a: Scope, b: Scope): boolean {
  if (isGlobal(a)) return true;
  if (isGlobal(b)) return false;
  if (a.kind === "app") return (b.kind === "app" || b.kind === "env") && a.app === b.app;
  return scopeString(a) === scopeString(b);
}

// A grant a permission comes from
export interface Source {
  role: string;
  scope: Scope;
  team?: string;
}

export interface Held {
  // Permissions of one group that come from the same grants
  permissions: PermissionInfo[];
  sources: Source[];
}

const sourceKey = (s: Source) => `${s.role}|${scopeString(s.scope)}|${s.team ?? ""}`;

// The grants that give a permission. One that a wider grant covers adds
// nothing, so it's left out.
export function sourcesOf(grants: Grant[], p: PermissionInfo): Source[] {
  const all = grants.filter((g) => g.permissions.includes(p.id) && appliesAt(p, g.scope.kind));
  return all
    .filter((g) => !all.some((o) => contains(o.scope, g.scope) && !contains(g.scope, o.scope)))
    .map(({ role, scope, team }) => ({ role, scope, team }));
}

// What grants add up to, by group
export function effective(grants: Grant[], catalog: PermissionInfo[]): { name: string; held: Held[] }[] {
  return permissionGroups(catalog)
    .map((group) => {
      const held: Held[] = [];
      for (const p of group.items) {
        const sources = sourcesOf(grants, p);
        if (!sources.length) continue;
        const key = sources.map(sourceKey).sort().join();
        const same = held.find((h) => h.sources.map(sourceKey).sort().join() === key);
        if (same) same.permissions.push(p);
        else held.push({ permissions: [p], sources });
      }
      return { name: group.name, held };
    })
    .filter((g) => g.held.length);
}

// What granting a role on a scope would do for someone who holds `current`:
// new permissions, ones they already have there, and ones that do nothing
// on that kind of scope
export function preview(current: Grant[], role: Permission[], scope: Scope, catalog: PermissionInfo[]) {
  const out = { adds: [] as PermissionInfo[], already: [] as PermissionInfo[], inert: [] as PermissionInfo[] };
  for (const p of catalog) {
    if (!role.includes(p.id)) continue;
    if (!appliesAt(p, scope.kind)) out.inert.push(p);
    else if (sourcesOf(current, p).some((s) => contains(s.scope, scope))) out.already.push(p);
    else out.adds.push(p);
  }
  return out;
}

// Where a permission would have to be granted to count
export function countsWhere(p: PermissionInfo): string {
  if (p.global_only) return "everywhere";
  if (p.applies === "database") return "on a database, a node or everywhere";
  return p.applies === "server" ? "on a node or everywhere" : p.applies === "app" ? "on an app or everywhere" : "on an app, a node or everywhere";
}
