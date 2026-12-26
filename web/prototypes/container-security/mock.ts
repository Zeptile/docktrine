// The API's answers about data.ts, as far as the pages with something about
// security ask. Changes last as long as the page's session (vite.config.ts).
import { limits, ofService, rank, sameProfile, tidy } from "../../src/lib/security";
import type { Permission, ProfileName, SecurityProfile } from "../../src/lib/api";
import { ENVS, MACHINES, nameOf, type Env, type Machine } from "./data";

export interface Answer { status: number; body?: unknown }
const ok = (body: unknown, status = 200): Answer => ({ status, body });
const no = (status: number, error: string): Answer => ({ status, body: { error } });

const EVERYTHING = ["apps.view", "apps.deploy", "apps.deploy_host", "apps.connect", "apps.destroy", "secrets.write", "backups.manage", "databases.view", "databases.manage", "containers.view", "containers.control", "containers.shell", "servers.view", "servers.manage", "dashboard.view", "routes.view", "routes.manage", "network.view", "network.manage", "alerts.manage", "users.manage", "audit.view"] as Permission[];
const VIEWER = ["apps.view", "containers.view", "servers.view"] as Permission[];

// Names as long as they get
const long = <T>(data: T): T => JSON.parse(JSON.stringify(data)
  .replaceAll("tor-1", "production-eu-central-1a.compute.internal.example.com").replaceAll("tor-2", "production-eu-central-1b.compute.internal.example.com")
  .replaceAll("billing", "customer-billing-and-invoicing-service").replaceAll("wiki", "internal-knowledge-base-and-runbooks").replaceAll("SESSION_SECRET", "APPLICATION_SESSION_COOKIE_SIGNING_SECRET"));

// view: fine, empty, error, slow (nodes don't answer), long (names), up (no node
// is away) or viewer
export function mock(view: string) {
  const now = () => new Date().toISOString();
  const machines: Machine[] = structuredClone(view === "fine" ? MACHINES.filter((m) => m.name === "hel-1") : view === "empty" ? MACHINES.filter((m) => !m.name) : MACHINES);
  const envs: Env[] = structuredClone(view === "fine" ? ENVS.filter((e) => ["notes", "runner"].includes(e.app)) : view === "empty" ? [] : ENVS);
  if (view === "long") { machines.splice(0, machines.length, ...long(machines)); envs.splice(0, envs.length, ...long(envs)); }
  if (view === "up") for (const m of machines) if (m.error) { m.error = undefined; m.checks = structuredClone(MACHINES.find((x) => x.name === "hel-1")!.checks); }
  const nodes = () => machines.filter((m) => m.name);
  const permissions = view === "viewer" ? VIEWER : EVERYTHING;

  const server = (m: Machine, i: number) => ({ id: i + 1, name: m.name, host: view === "fine" ? "unix:///var/run/docker.sock" : `ssh://docktrine@${m.name}`, is_default: i === 0, isolated: m.isolated, ports_closed: m.closed, minimum_profile: m.minimum, ingress_host: "10.90.0.2", ingress_port: 80 });
  const spec = (e: Env) => ({
    app: e.app, environment: e.env, node: e.nodes[0].node, origin: e.manifest ? undefined : "ui", host_ports: e.host_ports, security: e.running ?? e.security, secrets: e.reads.secrets.map((s) => s.key),
    ...(e.services ? { compose: `services:\n${e.services.map((s) => `  ${s}:\n    image: example/${s}`).join("\n")}\n` } : { image: e.image, port: 8080 }),
  });
  const deployment = (e: Env, id = e.deployment) => ({ id, environment_id: 1, app: e.app, environment: e.env, image: e.services ? e.services.map((s) => `example/${s}:1`).join(",") : e.image, spec: spec(e), status: "succeeded", log: "Deployed", created_by: "sam", created_at: new Date(Date.now() - 3 * 86_400_000).toISOString(), finished_at: new Date(Date.now() - 3 * 86_400_000 + 9000).toISOString() });
  const state = (e: Env) => e.quarantine && (e.quarantine.state === "on" && e.quarantine.deployment ? "deploying" : e.quarantine.state);
  const environment = (e: Env) => ({ id: envs.indexOf(e) + 1, app: e.app, name: e.env, server: e.nodes[0].node, is_preview: false, current_deployment_id: e.deployment, replicas: e.nodes.length, replica_list: e.nodes.map((n, i) => ({ ordinal: i + 1, server: n.node, state: "running", health: "healthy", deployment_id: e.deployment })), security: e.security, quarantine: state(e), created_at: now(), updated_at: now() });
  const containers = (e: Env, node: string) => (e.services ?? [""]).map((s) => ({ id: `${e.app}${s}${node}`.replace(/\W/g, "").padEnd(12, "0"), name: `${e.app}-${e.env}-${s || 1}`, service: s || undefined, image: s ? `example/${s}:1` : e.image, state: e.quarantine ? "paused" : "running", status: e.quarantine ? "Up 3 days (Paused)" : "Up 3 days" }));

  const trial = (e: Env) => e.trial && { id: 1, ...e.trial, deployment: undefined, by: undefined, created_by: e.trial.by, from_deployment_id: e.trial.deployment - 1, deployment_id: e.trial.deployment };
  const security = (e: Env) => ({ app: e.app, environment: e.env, security: e.security, running: e.running ?? e.security, nodes: e.nodes.map((n) => ({ ...n, minimum: machines.find((m) => m.name === n.node)?.minimum ?? "docker" })), trial: trial(e) });
  const quarantine = (e: Env) => {
    const q = e.quarantine;
    const complete = !!q && q.routes_done && q.nodes.every((n) => n.done);
    return {
      app: e.app, environment: e.env, quarantined: !!q, complete,
      quarantine: q && { ...q, state: state(e), deployment: undefined, deployment_id: q.deployment },
      reads: {
        secrets_of: e.env, secrets: e.reads.secrets.map((s) => s.key), databases: e.reads.databases.map(({ database, secret }) => ({ database, secret })),
        links: e.reads.links.map((l) => ({ app: l.split("/")[0], environment: l.split("/")[1] })), node: e.reads.node, node_known: complete,
      },
    };
  };
  const below = (name: string, profile: ProfileName) => envs.flatMap((e) => {
    const n = e.nodes.find((x) => x.node === name);
    if (!n) return [];
    const at = { app: e.app, environment: e.env, security: e.security };
    if (n.unknown) return [{ ...at, what: [], unknown: true }];
    const what = (e.services ?? [""]).filter((s) => rank(ofService(e.security, s).profile) < rank(profile))
      .map((s) => (s ? `runs ${s} with the ${ofService(e.security, s).profile} profile` : `runs with the ${e.security.profile} profile: ${limits(e.security)[0].toLowerCase()}`));
    return what.length ? [{ ...at, what }] : [];
  });

  // What the check before a try finds: notes keeps files only root writes to
  function plan(e: Env, to: SecurityProfile, minutes: number) {
    const from = e.running ?? e.security;
    return {
      from, to, minutes, gap: e.services ? "a stack's containers are replaced in place" : undefined, notes: [],
      blocked: e.app === "blog" && to.profile === "strict" && !to.user ? [`the image ${e.image} runs as root, which the strict profile doesn't allow: name another user with \`user\``] : [],
      volumes: e.app === "notes" && to.user ? [{ node: "hel-1", volume: "notes-production-data", path: "/data", user: to.user, files: 41, looked: 44, example: "/data/notes.sqlite", owner: "root" }] : [],
    };
  }

  const alert = (id: number, kind: string, subject: string, severity: string, message: string) => ({ id, kind, subject, severity, message, first_seen: new Date(Date.now() - 45 * 60_000).toISOString(), last_seen: now() });
  const alerts = () => [
    ...machines.flatMap((m) => m.containers.filter((c) => c.status === "looser").map((c) => alert(m.containers.indexOf(c) + 1, "container-looser", `${m.name} ${c.app}`, c.critical ? "critical" : "warning", `${c.name} ${c.more.join(" and ")}, which its deployment didn't give it. Deploy it again; if nobody changed it, put it in quarantine first.`))),
    ...machines.flatMap((m) => m.checks.filter((c) => c.status === "failed").map((c) => alert(20, "node-security", `${m.name} ${c.id}`, "critical", `${c.title}. ${c.fix}`))),
    ...(envs.length > 5 ? [alert(30, "database-backup", "wiki-db", "warning", "The last snapshot failed: no space left on device")] : []),
  ];
  const listed = () => envs.map((e) => ({ environment: environment(e), history: [], latest_deployment: deployment(e), current_deployment: deployment(e) }));

  return function answer(method: string, path: string, query: URLSearchParams, body: any): Answer | undefined | "never" {
    const [a, b, c, d, f] = path.split("/").slice(1).map(decodeURIComponent);
    const get = method === "GET";
    if (a === "me" && !b) return ok({ user: { id: 1, username: "sam", display_name: "Sam Porter", kind: "person" }, role: view === "viewer" ? "viewer" : "admin", access: { all: false, grants: [{ scope: { kind: "global" }, role: "x", permissions }] }, permissions, via: "session" });
    if (view === "error" && ["nodes", "apps"].includes(a) && (a !== "apps" || d === "security")) return no(500, "the server didn't answer");
    if (a === "gateway" && b === "checks") return view === "slow" ? "never" : ok(checks(machines.find((m) => !m.name)!));
    if (a === "alerts" && !b) return ok(alerts());
    if (a === "apps" && !b) return ok(listed());
    if (a === "containers" && !b && get) return ok(envs.filter((e) => e.nodes.some((n) => n.node === (query.get("server") || nodes()[0]?.name))).flatMap((e) => containers(e, query.get("server") || nodes()[0].name).map((x) => ({ ...x, app: e.app, env: e.env, created: now(), status: x.state, state: { Running: true, Paused: !!e.quarantine, ExitCode: 0, StartedAt: now(), FinishedAt: now() }, labels: {}, ports: [] }))));
    if (a === "containers" && b && get) {
      const e = envs.find((x) => containers(x, query.get("server") ?? "").some((k) => k.id === b));
      return e ? ok({ id: b, name: `/${containers(e, "")[0].name}`, app: e.app, env: e.env, labels: {} }) : no(404, "no such container");
    }
    if (a === "network" && !b) return ok({ enabled: true, network: { cidr: "10.90.0.0/24", listen_port: 51820, endpoint: "wg.example.com", mtu: 1420, keepalive: 25, device_expiry_days: 90 }, members: nodes().map((m, i) => ({ id: i, kind: "node", server: m.name, address: `10.90.0.${i + 2}`, status: m.error ? "down" : "up", intermittent: false, last_handshake_at: new Date(Date.now() - (m.error ? 900 : 75 + 20 * i) * 1000).toISOString(), endpoint: `198.51.100.${21 + i}:51820`, rx_bytes: 15.4e9 / (i + 1), tx_bytes: 10.9e9 / (i + 1), created_at: now() })), hub: { container: "docktrine-wg", image: "", want_image: "", state: "running", mode: "kernel", listen_port: 51820, in_sync: true, warnings: [] }, firewall: null });
    if (a === "network" && b === "devices") return ok([]);
    if (a === "joins") return ok([]);
    if (a === "config") return ok({ routes_hostnames: true, builtin_registry: "" });
    if (a === "routes" && get) return b === "state" ? no(503, "no load balancer") : ok([]);
    if (a === "links" && get) return ok({ links: [], services: [] });
    if (a === "dashboard") return ok({ at: now(), servers: [], attention: [{ severity: "failed", kind: "deploy", subject: "notes/dev", title: "failed its last deploy", detail: "#12: no space left on device", link: "#/apps/notes/dev" }, { severity: "warning", kind: "sign-in", subject: "sam", title: "5 failed sign-ins as sam", detail: "From 203.0.113.9", link: "#/access/audit" }], deploys: [], backups: [], backup_bytes: 0, backups_30d: [], registry_30d: [], registry_unused_30d: [], access: { hours: Array.from({ length: 24 }, (_, i) => ({ at: new Date(Date.now() - (23 - i) * 3_600_000).toISOString(), actions: i, denied: 0, bad_sign_ins: 0 })), actions: 0, actors: 0, denied: 0, denied_by: [], bad_sign_ins: 0, bad_sign_in_sources: [] } });
    if (a === "registry") return ok({ enabled: false, external: "", push_to: "" });
    if (a === "databases") return ok([]);
    if (a === "deployments") {
      if (get) { const e = envs.find((x) => String(x.deployment) === b); return e ? ok(deployment(e)) : no(404, "no such deployment"); }
      const e = envs.find((x) => x.app === body.app && x.env === body.environment);
      if (e) { e.security = body.security ?? e.security; delete e.running; delete e.trial; e.deployment++; return ok(deployment(e), 202); }
      return ok({ id: 500, app: body.app, environment: body.environment, image: body.image, spec: body, status: "running", created_at: now() }, 202);
    }
    if (a === "version") return ok({ version: "0.5.2", commit: "", min_cli: "0.1.0" });
    if (a === "catalog") return ok([]);
    if (a === "images" && b === "inspect") return ok({ image: query.get("image"), ports: [8080], volumes: [] });
    if (a === "stacks" && b === "inspect") return ok({ services: ["web", "worker", "db"].map((name) => ({ name, image: `example/${name}`, ports: [], volumes: [] })), variables: [] });
    if (a === "launch" && b === "preflight") {
      const m = machines.find((x) => x.name === body.node);
      const low = rank(body.security?.profile ?? "docker") < rank(m?.minimum ?? "docker");
      return ok({ checks: [low
        ? { id: "minimum", status: "warning", title: `Below ${body.node}'s security minimum`, detail: `The minimum is the ${m!.minimum} profile. Deploying it needs the right to reach the node, and you'll confirm it.` }
        : { id: "minimum", status: "ok", title: `Runs within ${body.node}'s security minimum` }] });
    }

    if (a === "nodes") {
      if (!b) return ok(nodes().map(server));
      const m = machines.find((x) => x.name === b && b);
      if (!m) return no(404, `no node called ${b}`);
      if (c === "health") return ok({ reachable: !m.error, error: m.error, server_version: "29.10.0", os: "Debian 13", cpus: 4, memory_bytes: 8e9, containers: m.running, containers_running: m.running, images: 30, ingress: "running" });
      if (c === "checks") return view === "slow" ? "never" : ok(checks(m));
      if (c === "container-checks" && get) return view === "slow" ? "never" : ok({ node: m.name, at: now(), error: m.error, running: m.running, containers: m.containers.map(run) });
      if (c === "container-checks" && method === "POST") { const x = m.containers.find((k) => k.name === body.container)!; x.accepted = { reason: body.reason, by: "sam", at: now() }; return ok(run(x)); }
      if (c === "container-checks") { delete m.containers.find((k) => k.name === f)!.accepted; return { status: 204 }; }
      if (c === "minimum" && get) { const p = (query.get("profile") ?? m.minimum) as ProfileName; return ok({ node: m.name, minimum: m.minimum, profile: p, below: below(m.name, p) }); }
      if (c === "minimum") {
        m.minimum = body.minimum;
        Object.assign(m.checks.find((k) => k.id === "minimum")!, m.minimum === "docker" ? { status: "warning", title: "The node has no minimum security profile" } : { status: "ok", title: `Deploys below the ${m.minimum} profile need host access`, detail: undefined });
        return ok({ node: m.name, minimum: m.minimum, profile: m.minimum, below: below(m.name, m.minimum) });
      }
      if (c === "isolation" && get) return ok({
        node: m.name, isolated: m.isolated, seconds: 10, shared: [], warnings: [], redeploy: [],
        talks: m.isolated ? [] : [
          { consumer: { app: "status-page", environment: "production" }, provider: { app: "wiki", environment: "production" }, service: "db", protocol: "tcp", port: 5432, via: "network" },
          { consumer: { app: "billing", environment: "production" }, provider: { app: "analytics", environment: "production" }, protocol: "tcp", port: 9000, via: "network" },
        ],
        manifest: m.isolated ? [] : [
          { environment: { app: "analytics", environment: "production" }, yaml: "private:\n  - port: 9000\n    allow: [billing/production]" },
          { environment: { app: "billing", environment: "production" }, yaml: "uses: [analytics/production]" },
        ],
      });
      if (c === "host-ports" && get) return ok({ ...(m.report ?? { node: m.name, seconds: 10, left_out: [], connections: [], manifest: [], host_network: [], warnings: [] }), closed: m.closed });
      if (c === "host-ports") { m.closed = body.closed; Object.assign(m.checks.find((k) => k.id === "host-ports")!, { status: "ok", title: "The node's own ports are closed to containers" }); return ok({ closed: m.closed, checked: ["Docker", "the ingress"], warnings: [] }); }
      return;
    }

    if (a === "apps") {
      const e = envs.find((x) => x.app === b && x.env === c);
      if (!e) return no(404, `no environment ${b}/${c}`);
      if (!d && get) return ok({ environment: environment(e), deployments: [deployment(e)], hostnames: [`${e.app}.example.com`], containers: containers(e, e.nodes[0].node) });
      if (d === "secrets" && get) return ok([...e.reads.secrets, ...e.reads.databases.map((x) => ({ key: x.secret, updated_at: x.updated_at }))]);
      if (d === "backups" && get) return ok({ dir: "/var/lib/docktrine/backups", backups: [], volumes: [] });
      if (d === "security" && !f && get) return ok(security(e));
      if (d === "security" && f === "try") {
        const p = plan(e, body.security, body.minutes);
        if (sameProfile(tidy(p.from), tidy(p.to))) return no(400, "it runs with that already");
        if (body.dry_run) return ok({ plan: p });
        if (p.blocked.length || (p.volumes.length && !body.anyway)) return no(409, "the check found something");
        e.trial = { state: "watching", security: body.security, previous: p.from, minutes: body.minutes, deployment: ++e.deployment, reasons: [], by: "sam", created_at: now() };
        e.running = body.security;
        return ok({ plan: p, trial: trial(e) }, 202);
      }
      if (d === "quarantine" && f === "lift") {
        if (body.how === "deploy") e.quarantine!.deployment = ++e.deployment;
        else delete e.quarantine;
        return ok({ ...quarantine(e), deployment: body.how === "deploy" ? deployment(e) : undefined });
      }
      if (d === "quarantine") {
        if (method === "POST") {
          e.quarantine = { state: "on", reason: body.reason, by: "sam", at: now(), routes_done: true, nodes: e.nodes.map((n) => ({ server: n.node, done: true, containers: [{ name: `${nameOf(e).replace("/", "-")}-1`, state: "paused" }] })) };
          for (const m of machines) m.containers = m.containers.filter((x) => x.app !== nameOf(e));
        }
        return ok(quarantine(e));
      }
    }
  };

  function checks(m: Machine) {
    return { node: m.name, gateway: !m.name, at: now(), versions_date: "2026-12-25", error: m.error, checks: m.checks };
  }
  function run(c: Machine["containers"][number]) {
    const [app, environment] = c.app?.split("/") ?? [];
    return { ...c, critical: undefined, id: c.name, app, environment, accepted: c.accepted && { container: c.name, image: c.image, reaches: c.reaches, ...c.accepted } };
  }
}
