import type { Scope } from "$lib/api";

// "env:shop/prod" -> { kind: "env", app: "shop", env: "prod" }
export function parseScope(s: string): Scope {
  if (s === "*" || !s) return { kind: "global" };
  const [kind, rest] = [s.slice(0, s.indexOf(":")), s.slice(s.indexOf(":") + 1)];
  if (kind === "server") return { kind, server: rest };
  if (kind === "app") return { kind, app: rest };
  if (kind === "db") return { kind, database: rest };
  const [app, env] = rest.split("/");
  return { kind: "env", app, env };
}
