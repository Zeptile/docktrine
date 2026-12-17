// The browser's copy of internal/access: whether to offer an action. The
// API decides for real; these only keep buttons people can't use out of
// the way.
import type { AccessSet, Grant, Permission, PermissionInfo, Scope } from "./api";

// What each kind of scope can reach, by what a permission applies to. A
// server (node) scope covers its environments and containers, not registry
// images; an app scope covers no node; an environment scope covers only
// its environment and containers. Mirrors access.AppliesAt.
const reaches: Record<string, string[]> = {
  server: ["env", "container", "server"],
  app: ["env", "container", "app"],
  env: ["env", "container"],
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
}

// The same as GlobalOnly in internal/access; TestWebKnowsThePermissions
// (cmd/api) fails when they differ
const globalOnly = new Set<Permission>(["users.manage", "keys.manage", "audit.view", "import.run", "dashboard.view", "docktrine.update", "routes.view", "routes.manage", "network.route", "network.view", "network.manage"]);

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
  return set.all || set.grants.some((g) => has(g, p));
}

export function scopeString(s: Scope): string {
  switch (s.kind) {
    case "server":
      return `server:${s.server}`;
    case "app":
      return `app:${s.app}`;
    case "env":
      return `env:${s.app}/${s.env}`;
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
  }
  return "everywhere";
}

export const permissionGroups = (catalog: PermissionInfo[]) => {
  const groups: { name: string; items: PermissionInfo[] }[] = [];
  for (const p of catalog) {
    let g = groups.find((x) => x.name === p.group);
    if (!g) groups.push((g = { name: p.group, items: [] }));
    g.items.push(p);
  }
  return groups;
};
