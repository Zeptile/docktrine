// The guides and API reference shown at #/docs. The guides are the
// repository's own Markdown, built into the server (guides.go) and served at
// /api/docs/<path>, so they always match the version that's running.

export const REPO = "https://github.com/Zeptile/docktrine";

export interface Guide {
  slug: string;
  path: string;
  title: string;
  blurb: string;
  group: string;
}

const GROUPS: { group: string; items: Omit<Guide, "group">[] }[] = [
  {
    group: "Get started",
    items: [
      { slug: "gateway", path: "deploy/README.md", title: "Install the server", blurb: "One command on your gateway, then add nodes" },
      { slug: "migrating", path: "docs/migrating.md", title: "Migrating an existing install", blurb: "From NPM or SSH tunnels to the load balancer" },
      { slug: "cli", path: "docs/cli.md", title: "CLI", blurb: "Install, commands and the Claude Code skill" },
      { slug: "manifest", path: "docs/manifest.md", title: "docktrine.yaml", blurb: "Every field, images, Compose apps, previews" },
    ],
  },
  {
    group: "Running apps",
    items: [
      { slug: "launching", path: "docs/launching.md", title: "Launching apps", blurb: "Known apps, Git stacks, preflight, updates" },
      { slug: "operations", path: "docs/operations.md", title: "Deploys, backups & shells", blurb: "How deploys work, backups and restores" },
      { slug: "databases", path: "docs/databases.md", title: "Managed databases", blurb: "PostgreSQL for your apps: links, snapshots, restore, replicas, a lost node" },
      { slug: "dashboard", path: "docs/dashboard.md", title: "Dashboard", blurb: "What needs attention, usage and disk projections" },
      { slug: "import-portainer", path: "docs/import-portainer.md", title: "Moving from Portainer", blurb: "Take over stacks and containers, data included" },
    ],
  },
  {
    group: "Teams & automation",
    items: [
      { slug: "access", path: "docs/access.md", title: "Access & audit log", blurb: "Roles, scoped grants, teams, passkeys and codes, API keys" },
      { slug: "alerts", path: "docs/alerts.md", title: "Alerts", blurb: "Webhooks, Discord, Slack, ntfy and email; the heartbeat; checking signatures" },
      { slug: "routes", path: "docs/routes.md", title: "Routes & load balancer", blurb: "Custom routes, TCP and UDP, troubleshooting" },
      { slug: "firewall", path: "docs/firewall.md", title: "Web application firewall", blurb: "Detect and block attacks, read events, false positives, rate limits, bans" },
      { slug: "containers", path: "docs/containers.md", title: "Container security", blurb: "Profiles, a node's minimum and own ports, checks, quarantine" },
      { slug: "network", path: "docs/network.md", title: "Private network", blurb: "WireGuard, private services, your devices, docktrine connect" },
      { slug: "mcp", path: "docs/mcp.md", title: "AI assistants (MCP)", blurb: "Run Docktrine from Claude Code and others" },
    ],
  },
  {
    group: "Reference",
    items: [{ slug: "server", path: "docs/server.md", title: "Server configuration", blurb: "Environment variables and the registry" }],
  },
  {
    group: "Roadmap",
    items: [
      { slug: "roadmap", path: "docs/roadmap.md", title: "What's next", blurb: "The next milestones and why in that order" },
      { slug: "load-balancer", path: "docs/roadmap/load-balancer.md", title: "Load balancer (built)", blurb: "Why it exists and the decisions behind it" },
      { slug: "waf", path: "docs/roadmap/waf.md", title: "Web application firewall (built)", blurb: "Why it exists and the decisions behind it" },
      { slug: "security", path: "docs/roadmap/security.md", title: "Security (built)", blurb: "Alerts, second factor, approvals, limits and bans: why, and the decisions" },
      { slug: "managed-databases", path: "docs/roadmap/managed-databases.md", title: "Managed databases (built)", blurb: "Why it exists and the decisions behind it" },
      { slug: "blob-storage", path: "docs/roadmap/blob-storage.md", title: "Storage layer", blurb: "Backups, buckets and SQLite that survive a lost machine" },
      { slug: "static-hosting", path: "docs/roadmap/static-hosting.md", title: "Static hosting and CDN", blurb: "Sites served from blob storage, like CloudFront" },
      { slug: "compute-queue", path: "docs/roadmap/compute-queue.md", title: "Compute queue", blurb: "Jobs on any node with room, spare machines included" },
    ],
  },
];

export const GUIDE_GROUPS = GROUPS.map((g) => ({ group: g.group, items: g.items.map((d) => ({ ...d, group: g.group })) }));
export const GUIDES: Guide[] = GUIDE_GROUPS.flatMap((g) => g.items);
export const guideByPath = new Map(GUIDES.map((d) => [d.path, d]));
export const guideBySlug = new Map(GUIDES.map((d) => [d.slug, d]));

// A link as written in the Markdown, made to work here: other guides become
// routes, anything else in the repository goes to GitHub.
export function resolveLink(href: string, from: Guide): { href: string; external?: boolean } {
  if (/^[a-z]+:/i.test(href)) return { href, external: true };
  if (href.startsWith("#")) return { href: `#/docs/${from.slug}/${href.slice(1)}` };
  const [file, frag] = href.split("#");
  const path = new URL(file, `https://x/${from.path}`).pathname.slice(1);
  const doc = guideByPath.get(path);
  if (doc) return { href: `#/docs/${doc.slug}${frag ? "/" + frag : ""}` };
  return { href: `${REPO}/blob/main/${path}${frag ? "#" + frag : ""}`, external: true };
}

// GitHub's heading ids, so links written for GitHub land in the same place
export function slugger() {
  const seen = new Map<string, number>();
  return (text: string) => {
    const s = text
      .toLowerCase()
      .trim()
      .replace(/[^\p{L}\p{N}\s_-]/gu, "")
      .replace(/\s/g, "-");
    const n = seen.get(s) ?? 0;
    seen.set(s, n + 1);
    return n ? `${s}-${n}` : s;
  };
}

const fetched = new Map<string, Promise<string>>();
export function fetchGuide(path: string): Promise<string> {
  if (!fetched.has(path)) {
    const p = fetch(`/api/docs/${path}`).then((r) => {
      if (!r.ok) throw new Error(`${path}: ${r.status}`);
      return r.text();
    });
    p.catch(() => fetched.delete(path));
    fetched.set(path, p);
  }
  return fetched.get(path)!;
}

export const esc = (s: unknown) =>
  String(s ?? "").replace(/[&<>"']/g, (c) => ({ "&": "&amp;", "<": "&lt;", ">": "&gt;", '"': "&quot;", "'": "&#39;" })[c]!);

/* ---------------- API reference, from the server's Swagger 2.0 spec ---------------- */

export const API_TAGS: [string, string, string][] = [
  ["apps", "Apps", "Environments of your apps: status, logs, updates and destroying them."],
  ["deployments", "Deployments", "Start a deploy and follow it. Deploys run in the background; poll a deployment for its outcome."],
  ["secrets", "Secrets", "Write-only: values go in and are never returned. Changes apply on the next deploy."],
  ["backups", "Backups", "Volume backups of an environment, and restoring them."],
  ["launch", "Launch", "The known-app catalog, stack and image inspection, preflight and DNS checks."],
  ["containers", "Containers", "Every container on your nodes, and shells into them."],
  ["nodes", "Nodes", "Compute nodes: health, ingress, pruning and shells."],
  ["servers", "Servers", "Adding nodes with a join command, and the server's own settings."],
  ["registry", "Registry", "The built-in image registry: repositories, tags and cleanup."],
  ["dashboard", "Dashboard", "What needs attention, and usage history."],
  ["import", "Import", "Taking over stacks and containers from Portainer."],
  ["users", "Users", "People, their invites, grants and suspension."],
  ["teams", "Teams", "Groups of people who share grants."],
  ["roles", "Roles", "Built-in and custom sets of permissions."],
  ["keys", "API keys", "Keys for the CLI, CI and AI assistants. Each acts with its owner's access."],
  ["auth", "Auth", "Signing in to the web UI and your own account."],
  ["audit", "Audit log", "Every change, who made it, and proof the log wasn't edited."],
  ["system", "System", "Version and health."],
];
const METHODS = ["get", "post", "put", "patch", "delete"] as const;
export type Method = (typeof METHODS)[number];

/* eslint-disable @typescript-eslint/no-explicit-any */
export type Schema = any;
export interface Spec {
  paths: Record<string, Record<string, Op>>;
  definitions: Record<string, Schema>;
}
export interface Param {
  name: string;
  in: string;
  required?: boolean;
  description?: string;
  type?: string;
  schema?: Schema;
}
export interface Op {
  summary?: string;
  description?: string;
  tags?: string[];
  parameters?: Param[];
  responses?: Record<string, { description?: string; schema?: Schema }>;
}
export interface Endpoint {
  id: string;
  tag: string;
  method: Method;
  path: string;
  op: Op;
}

let spec: Promise<Spec> | undefined;
export function loadSpec(): Promise<Spec> {
  spec ??= fetch("/api/swagger/doc.json").then((r) => {
    if (!r.ok) throw new Error(`spec: ${r.status}`);
    return r.json();
  });
  spec.catch(() => (spec = undefined));
  return spec;
}

// The spec's paths lack the /api prefix the real routes have; the registry's
// /v2/token is outside /api
export const apiPath = (p: string) => (p.startsWith("/v2/") ? p : "/api" + p);

export function groupEndpoints(s: Spec): { tag: string; label: string; blurb: string; ops: Endpoint[] }[] {
  const groups = new Map<string, Endpoint[]>(API_TAGS.map(([t]) => [t, []]));
  for (const [path, item] of Object.entries(s.paths)) {
    for (const method of METHODS) {
      const op = item[method];
      if (!op) continue;
      const tag = op.tags?.[0] || "system";
      if (!groups.has(tag)) groups.set(tag, []);
      const id = `${tag}-${method}-${path}`
        .toLowerCase()
        .replace(/[{}]/g, "")
        .replace(/[^a-z0-9]+/g, "-")
        .replace(/-$/, "");
      groups.get(tag)!.push({ id, tag, method, path, op });
    }
  }
  return [...groups]
    .filter(([, ops]) => ops.length)
    .map(([tag, ops]) => {
      const t = API_TAGS.find(([k]) => k === tag);
      return { tag, label: t?.[1] ?? tag, blurb: t?.[2] ?? "", ops };
    });
}

const refName = (ref: string) => ref.split("/").pop()!;

export function deref(s: Spec, schema: Schema): Schema {
  return schema?.$ref ? (s.definitions[refName(schema.$ref)] ?? {}) : (schema ?? {});
}

export function typeLabel(schema: Schema): string {
  if (!schema) return "";
  if (schema.$ref) return refName(schema.$ref).split(".").pop()!;
  if (schema.type === "array") return typeLabel(schema.items) + "[]";
  if (schema.type === "object" && schema.additionalProperties)
    return `map[string]${typeLabel(schema.additionalProperties) || "any"}`;
  return (schema.type || "object") + (schema.format ? ` (${schema.format})` : "") + (schema.enum ? ` · ${schema.enum.join(" | ")}` : "");
}

export interface Field {
  name: string;
  required: boolean;
  type: string;
  description: string;
  nested?: { label: string; fields: Field[] };
}

// The fields of an object (or of an array's items), with the fields of
// referenced objects nested two levels deep
export function fields(s: Spec, schema: Schema, depth = 0): Field[] {
  const obj = deref(s, schema?.type === "array" ? schema.items : schema);
  if (!obj.properties) return [];
  const req = new Set<string>(obj.required || []);
  return Object.entries(obj.properties as Record<string, Schema>).map(([name, p]) => {
    const inner = p.items ?? p;
    const nested =
      (p.$ref || p.items?.$ref) && depth < 2 && deref(s, inner).properties
        ? { label: typeLabel(p), fields: fields(s, inner, depth + 1) }
        : undefined;
    return { name, required: req.has(name), type: typeLabel(p), description: p.description || "", nested };
  });
}

function example(s: Spec, schema: Schema, depth = 0): unknown {
  const obj = deref(s, schema);
  if (depth > 3) return null;
  if (obj.example !== undefined) return obj.example;
  if (obj.enum) return obj.enum[0];
  if (obj.type === "array") return [example(s, obj.items || {}, depth + 1)];
  if (obj.properties)
    return Object.fromEntries(Object.entries(obj.properties).map(([k, p]) => [k, example(s, p, depth + 1)]));
  return ({ integer: 0, number: 0, boolean: false, string: "string" } as Record<string, unknown>)[obj.type] ?? {};
}

// A curl command for the endpoint, against this very server
export function curlFor(s: Spec, e: Endpoint, origin: string): string {
  const params = e.op.parameters || [];
  const q = params
    .filter((p) => p.in === "query" && p.required)
    .map((p) => `${p.name}=…`)
    .join("&");
  const body = params.find((p) => p.in === "body");
  const lines = [
    `curl${e.method === "get" ? "" : ` -X ${e.method.toUpperCase()}`} "${origin}${apiPath(e.path)}${q ? "?" + q : ""}"`,
    `  -H "X-API-Key: $DOCKTRINE_API_KEY"`,
  ];
  if (body) {
    lines.push(`  -H "Content-Type: application/json"`);
    lines.push(`  -d '${JSON.stringify(example(s, body.schema || {}), null, 2).replace(/\n/g, "\n  ")}'`);
  }
  return lines.join(" \\\n");
}
