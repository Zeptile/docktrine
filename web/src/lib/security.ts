// What the Security pages say of profiles, checks, tries and quarantines:
// the words and how bad it is, in one place for every page. No markup.
import type { AlertRow, AppSummary, CheckReport, ContainerReport, MachineCheck, ProfileName, QuarantineView, RunningContainer, SecurityProfile, SecurityTrial, SecurityView, Server, Spec, TryPlan } from "./api";
import type { Item, Level } from "./components/ui/state";

export const PROFILES: { id: ProfileName; label: string; text: string }[] = [
  { id: "docker", label: "Docker's own settings", text: "Everything Docker gives a container by default: sudo works, and nothing limits its processes." },
  { id: "default", label: "Default", text: "No new privileges, so sudo is refused; no raw network access; up to 2048 processes. Nearly every image runs like this." },
  { id: "strict", label: "Strict", text: "No capabilities, a read-only filesystem, up to 1024 processes, and never root unless you say so. Many images need a setting or two." },
];
export const rank = (p: string) => PROFILES.findIndex((x) => x.id === p);

export const list = (items: string[]) => (items.length < 2 ? (items[0] ?? "") : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`);
export const count = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
export const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);
const sentence = (s: string) => (!s || /[.!?]$/.test(s) ? s : `${s}.`);

// ---- Addresses

export const envHref = (app: string, env: string, rest = "security") =>
  `#/apps/${encodeURIComponent(app)}/${encodeURIComponent(env)}${rest ? `/${rest}` : ""}`;
// "" is the machine Docktrine runs on, when that's no node
export const machineHref = (name: string, rest = "") =>
  (name ? `#/security/nodes/${encodeURIComponent(name)}` : "#/security/gateway") + (rest ? `/${rest}` : "");
export const containerHref = (node: string, container: string) => machineHref(node, `container-${encodeURIComponent(container)}`);
export const machineName = (name: string) => name || "The gateway";

// ---- Profiles

// What a container with it may do, a phrase each
export function limits(s: SecurityProfile): string[] {
  const strict = s.profile === "strict";
  const back = s.cap_add?.length ? ` but ${list(s.cap_add)}` : "";
  return [
    s.profile === "docker" ? "Can gain new privileges, as with sudo" : `No new privileges, ${strict ? `no capabilities${back}` : `Docker's capabilities${s.cap_add?.includes("NET_RAW") ? "" : " without NET_RAW"}`}`,
    strict ? `Read-only, except ${list(["its volumes", "/tmp", ...(s.writable ?? [])])}` : "Writes to its own filesystem",
    s.pids || s.profile !== "docker" ? `Up to ${s.pids || (strict ? 1024 : 2048)} processes` : "No limit on processes",
    s.user ? `Runs as ${/^\d+$/.test(s.user) ? `user ${s.user}` : s.user}` : "Runs as the image's user",
    ...(s.sandbox === "gvisor" ? ["In gVisor, with a kernel of its own"] : []),
  ];
}

// One service of a stack: a profile and gVisor it doesn't set are the
// stack's. The other settings aren't, once it has any of its own
export function ofService(s: SecurityProfile, service: string): SecurityProfile {
  const own = s.services?.[service];
  const { services: _, ...stack } = s;
  return own ? { ...own, profile: own.profile || s.profile, sandbox: own.sandbox || s.sandbox } : stack;
}

const plain = (v: string) => (/^[\w./-]+$/.test(v) && !/^\d+$/.test(v) ? v : JSON.stringify(v));
function fields(s: SecurityProfile): [string, string][] {
  const out: [string, string][] = [];
  if (s.profile) out.push(["profile", s.profile]);
  if (s.user) out.push(["user", plain(s.user)]);
  if (s.writable?.length) out.push(["writable", `[${s.writable.map(plain).join(", ")}]`]);
  if (s.pids) out.push(["pids", String(s.pids)]);
  if (s.cap_add?.length) out.push(["cap_add", `[${s.cap_add.join(", ")}]`]);
  if (s.sandbox) out.push(["sandbox", s.sandbox]);
  return out;
}

// As in docktrine.yaml
export function yaml(s: SecurityProfile, env: string): string {
  const own = Object.entries(s.services ?? {}).sort(([a], [b]) => a.localeCompare(b));
  const f = fields(s);
  const head = `environments:\n  ${env}:\n    security:`;
  if (f.length === 1 && !own.length) return `${head} ${s.profile}`;
  const lines = f.map(([k, v]) => `      ${k}: ${v}`);
  if (own.length) lines.push("      services:", ...own.map(([name, o]) => {
    const of = fields(o);
    return `        ${name}: ${of.length === 1 && o.profile ? o.profile : `{ ${of.map((x) => x.join(": ")).join(", ")} }`}`;
  }));
  return [head, ...lines].join("\n");
}

export const sameProfile = (a: SecurityProfile, b: SecurityProfile) => yaml(a, "") === yaml(b, "");

// What deploying a version again sends: with the profile a deploy that names
// none gets, not the one it ran with then
export const redeploySpec = (spec: Spec, e: { security?: SecurityProfile }): Spec => (e.security ? { ...spec, security: e.security } : spec);

// Whether next takes something out of gVisor, which a try doesn't
export function leavesSandbox(s: SecurityProfile, next: SecurityProfile): boolean {
  const names = ["", ...Object.keys(s.services ?? {}), ...Object.keys(next.services ?? {})];
  return names.some((n) => ofService(s, n).sandbox === "gvisor" && ofService(next, n).sandbox !== "gvisor");
}

// A try's advice, as "writable: [/run]", put into what was tried. Advice
// about a service goes to that service
export function withAdvice(s: SecurityProfile, add: string, service = ""): SecurityProfile {
  if (service) {
    const own = s.services?.[service] ?? { ...ofService(s, service), profile: "" as const, sandbox: undefined };
    return { ...s, services: { ...s.services, [service]: withAdvice(own, add) } };
  }
  const next = { ...s };
  for (const [, key, value] of add.matchAll(/(\w+): (\[[^\]]*\]|[^,]+)/g)) {
    const items = value.replace(/^\[|\]$/g, "").split(/,\s*/).filter(Boolean).map((v) => v.trim().replace(/^"|"$/g, ""));
    if (!items.length) continue;
    if (key === "writable") next.writable = [...new Set([...(s.writable ?? []), ...items])];
    if (key === "cap_add") next.cap_add = [...new Set([...(s.cap_add ?? []), ...items])];
    if (key === "user") next.user = items[0];
    if (key === "profile" && rank(items[0]) >= 0) next.profile = items[0] as ProfileName;
    if (key === "pids") next.pids = Number(items[0]) || next.pids;
  }
  return next;
}

// Without what its profile doesn't take: the form keeps that for when
// someone picks the other one again
export function tidy(s: SecurityProfile, stack = ""): SecurityProfile {
  const profile = s.profile || stack;
  const { writable, cap_add, services, ...rest } = s;
  const out: SecurityProfile = { ...rest };
  if (profile === "strict" && writable?.length) out.writable = writable;
  if (profile !== "docker" && cap_add?.length) out.cap_add = cap_add;
  const own = Object.entries(services ?? {}).map(([n, o]) => [n, tidy(o, profile)] as const).filter(([, o]) => fields(o).length);
  if (own.length) out.services = Object.fromEntries(own);
  for (const k of ["user", "pids", "sandbox"] as const) if (!out[k]) delete out[k];
  return out;
}

// ---- Tries

// What was tried with what it lacked, to try again. Nothing when all that
// helps is a looser profile, which is a deploy
export function tryAgain(t: SecurityTrial): SecurityProfile | undefined {
  let next = t.security;
  for (const r of t.reasons) {
    if (!r.add) continue;
    const with_ = withAdvice(next, r.add, r.service);
    const at = (s: SecurityProfile) => rank((r.service ? ofService(s, r.service) : s).profile);
    if (at(with_) >= at(t.previous)) next = with_;
  }
  next = tidy(next);
  return sameProfile(next, tidy(t.security)) || sameProfile(next, tidy(t.previous)) ? undefined : next;
}

export const trialActive = (t?: SecurityTrial) => !!t && ["deploying", "watching", "going_back"].includes(t.state);
export function trialState(t: SecurityTrial): { level: Level; text: string } {
  const p = t.security.profile;
  switch (t.state) {
    case "deploying": return { level: "busy", text: `Deploying with ${p}` };
    case "watching": return { level: "busy", text: `Watching ${p}` };
    case "going_back": return { level: "busy", text: `Going back to ${t.previous.profile}` };
    case "kept": return { level: "ok", text: `Kept ${p}` };
    case "put_back": return { level: "warn", text: `${capital(p)} didn't work, back on ${t.previous.profile}` };
    case "failed": return { level: "bad", text: `${capital(p)} didn't work, nor did going back` };
    case "unsure": return { level: "off", text: "Ended without an answer" };
  }
}

// What the check before a try found, for ui/Checks
export function planLines(p: TryPlan, stack: boolean) {
  const what = stack ? "Its services" : "It";
  return [
    ...p.blocked.map((b, i) => ({ id: `blocked ${i}`, status: "failed" as const, title: capital(b) })),
    ...p.volumes.map((v) => ({
      id: `volume ${v.node} ${v.service ?? ""} ${v.path}`, status: "failed" as const,
      title: `${v.service ? `${v.service}: user` : "User"} ${v.user} couldn't write to its volume ${v.volume}`,
      detail: `${v.files} of the ${count(v.looked, "file")} looked at on ${v.node}, such as ${v.example}, ${v.files === 1 ? "is" : "are"} ${v.owner}'s. The app may look healthy and save nothing: give the files to that user first.`,
    })),
    ...(p.blocked.length ? [] : [{ id: "starts", status: "ok" as const, title: `${what} can start with ${p.to.profile}` }]),
    p.gap
      ? { id: "gap", status: "info" as const, title: "It's down for a moment, twice if it goes back", detail: sentence(capital(p.gap)) }
      : { id: "gap", status: "ok" as const, title: "It keeps answering: the old container serves until the new one is healthy" },
    ...p.notes.map((n, i) => ({ id: `note ${i}`, status: "info" as const, title: n })),
  ];
}

// ---- Machines

// A node, or the gateway, with what was read of it so far
export interface Machine {
  // Empty for the gateway when it isn't a node
  name: string;
  server?: Server;
  checks?: CheckReport;
  containers?: ContainerReport;
  // Why Docktrine itself couldn't say
  checksError?: string;
  containersError?: string;
}

export const errorOf = (m: Machine) => m.checksError ?? m.checks?.error;
export const runsError = (m: Machine) => m.containersError ?? m.containers?.error;
// Both answers are in, whatever they say
export const answered = (m: Machine) => !!(m.checks || m.checksError) && (!m.name || !!(m.containers || m.containersError));

export const LEVEL: Record<MachineCheck["status"], Level> = { failed: "bad", warning: "warn", unknown: "off", ok: "ok" };
const ORDER: MachineCheck["status"][] = ["failed", "warning", "unknown", "ok"];
export const worstFirst = (cs: MachineCheck[]) => [...cs].sort((a, b) => ORDER.indexOf(a.status) - ORDER.indexOf(b.status));
const checksOf = (m: Machine) => m.checks?.checks ?? [];

export function machineState(m: Machine): { level: Level; text: string; note: string } {
  const n = (s: MachineCheck["status"]) => checksOf(m).filter((c) => c.status === s).length;
  if (errorOf(m)) return { level: "off", text: "Not known", note: "It couldn't be asked" };
  if (!m.checks) return { level: "off", text: "Looking…", note: "" };
  const [failed, warned, unknown] = [n("failed"), n("warning"), n("unknown")];
  const note = [failed && warned ? `${warned} to improve` : "", unknown && (failed || warned) ? `${unknown} not known` : ""].filter(Boolean).join(", ");
  if (failed) return { level: "bad", text: `${failed} serious`, note };
  if (warned) return { level: "warn", text: `${warned} to improve`, note };
  if (unknown || !checksOf(m).length) return { level: "off", text: unknown ? `${unknown} not known` : "Not known", note: "" };
  return { level: "ok", text: "All fine", note: "" };
}

// Its own ports, as its agent says they are: what they should be isn't that
export function portsState(m: Machine): { level: Level; text: string } {
  const c = errorOf(m) ? undefined : checksOf(m).find((c) => c.id === "host-ports");
  if (c?.status === "ok") return { level: "ok", text: "Closed" };
  if (c?.status === "warning") return { level: "warn", text: "Open to containers" };
  return { level: "off", text: "Not known" };
}

// It gained a way to the node, as the alert's critical
export const critical = (c: RunningContainer) =>
  c.status === "looser" && c.more.some((x) => c.reaches.includes(x) || x.startsWith("can write to the node's "));
export const appOf = (c: RunningContainer) => (c.app ? `${c.app}/${c.environment}` : "");
export const runsOf = (m: Machine) => (runsError(m) ? [] : (m.containers?.containers ?? []));
// Those someone should look at
export const toLookAt = (m: Machine) => runsOf(m).filter((c) => c.status !== "unknown" && !c.accepted);

// The lamp beside its name: also what runs there counts
export function machineLevel(m: Machine): Level {
  const s = machineState(m).level;
  if (runsOf(m).some(critical)) return "bad";
  if (s === "bad") return s;
  if (s === "ok" && m.name && !(m.containers && !runsError(m))) return "off";
  return s !== "warn" && toLookAt(m).length ? "warn" : s;
}

// What Docktrine does itself about a check: a button instead of the command
export function checkAction(m: Machine, c: MachineCheck): { label: string; href: string } | undefined {
  if (c.status === "ok" || errorOf(m)) return;
  if (c.id === "host-ports" && c.status === "warning") return { label: "Close them", href: machineHref(m.name, "ports") };
  if (c.id === "minimum") return { label: (m.server?.minimum_profile ?? "docker") === "docker" ? "Set one" : "What's below", href: machineHref(m.name, "minimum") };
  if (c.id === "ingress") return { label: "Install it again", href: "#/nodes" };
}

// ---- Environments

// An environment with what was read of it so far
export interface EnvSecurity {
  app: string;
  env: string;
  nodes: string[];
  // As the list of apps has it
  security?: SecurityProfile;
  inQuarantine?: AppSummary["environment"]["quarantine"];
  view?: SecurityView;
  quarantine?: QuarantineView;
  // Its profile couldn't be read
  error?: string;
}

export const nameOf = (e: { app: string; env: string }) => `${e.app}/${e.env}`;
export const profileOf = (e: EnvSecurity): SecurityProfile | undefined => e.view?.security ?? e.security ?? e.view?.running;
export const quarantined = (q?: string) => q === "on" || q === "deploying";

// The name of the quarantined environment of what app and env a container is
// of; undefined for any other
export function quarantineOf(apps: AppSummary[], app?: string, env?: string): string | undefined {
  const e = app ? apps.find((a) => a.environment.app === app && a.environment.name === env)?.environment : undefined;
  return e && quarantined(e.quarantine) ? `${e.app}/${e.name}` : undefined;
}

// A node's line on the Nodes page: only what is known without looking at
// it, so it never says that all is fine
export function nodeLine(s: Server, alerts: AlertRow[]): { level: Level; text: string } {
  const serious = alerts.filter((a) => a.kind === NODE && a.subject.startsWith(`${s.name} `)).length;
  const looser = new Set(alerts.filter((a) => a.kind === LOOSER && a.subject.startsWith(`${s.name} `)).map((a) => a.subject)).size;
  const text = [
    serious ? `${count(serious, "serious problem")}` : "",
    looser ? `${count(looser, "app")} with more than deployed` : "",
    s.ports_closed ? "own ports closed" : "own ports open",
    (s.minimum_profile ?? "docker") === "docker" ? "no minimum" : `minimum ${s.minimum_profile}`,
  ].filter(Boolean).join(", ");
  return { level: serious ? "bad" : looser ? "warn" : "off", text: capital(text) };
}

const LOOSER = "container-looser";
const NODE = "node-security";
// The open alerts of what runs with more than it was given: their subject
// is the node and the environment. Whoever sees the app sees them
export function looserAlerts(alerts: AlertRow[], name: string): { node: string; critical: boolean; message: string }[] {
  return alerts.filter((a) => a.kind === LOOSER && a.subject.endsWith(` ${name}`))
    .map((a) => ({ node: a.subject.slice(0, -name.length - 1), critical: a.severity === "critical", message: a.message }));
}

export function envState(e: EnvSecurity, alerts: AlertRow[], machines: Machine[] = []): { level: Level; text: string } | undefined {
  if (e.inQuarantine === "deploying") return { level: "busy", text: "Quarantine, being lifted" };
  if (e.inQuarantine === "lifting") return { level: "warn", text: "Quarantine lifted, not everywhere" };
  if (e.inQuarantine) return e.quarantine && !e.quarantine.complete ? { level: "bad", text: "In quarantine, not everywhere" } : { level: "warn", text: "In quarantine" };
  // A node that was just looked at knows better than its alert
  const known = machines.filter((m) => m.containers && !runsError(m));
  const running = known.flatMap(runsOf).filter((c) => c.status === "looser" && appOf(c) === nameOf(e));
  const alerted = looserAlerts(alerts, nameOf(e)).filter((a) => !known.some((m) => m.name === a.node));
  if (running.some(critical) || alerted.some((a) => a.critical)) return { level: "bad", text: "Has a way to its node it wasn't given" };
  if (running.length || alerted.length) return { level: "warn", text: "Runs with more than deployed" };
  const t = e.view?.trial;
  if (t && (t.state === "failed" || trialActive(t))) return trialState(t);
}

export function minimumState(n: SecurityView["nodes"][number]): { level: Level; text: string; note: string } {
  if (n.minimum === "docker") return { level: "off", text: "No minimum", note: "" };
  if (n.below.length) return { level: "warn", text: "Below it", note: capital(list(n.below)) };
  if (n.unknown) return { level: "off", text: "Not known", note: "Its next deploy tells" };
  return { level: "ok", text: "Within it", note: "" };
}

// ---- What a quarantined app could read

export interface Read {
  id: string;
  what: "Secret" | "Database" | "Private service";
  name: string;
  // Since the quarantine began; undefined where Docktrine can't tell
  changed?: boolean;
  action?: { label: string; href: string };
}

// secrets: when each was last set, undefined when that couldn't be read. A
// database's connection string is one too, so a new password shows there
export function readsOf(q: QuarantineView, secrets: { key: string; updated_at: string }[] | undefined): Read[] {
  const since = q.quarantine ? Date.parse(q.quarantine.at) : NaN;
  const changed = (key: string) => {
    const s = secrets?.find((s) => s.key === key);
    return s && !Number.isNaN(since) ? Date.parse(s.updated_at) > since : undefined;
  };
  const r = q.reads;
  return [
    ...r.secrets.map((key) => ({ id: `secret ${key}`, what: "Secret" as const, name: key, changed: changed(key), action: { label: "Change", href: envHref(q.app, r.secrets_of, "secrets") } })),
    ...r.databases.map((d) => ({ id: `database ${d.database} ${d.secret}`, what: "Database" as const, name: `${d.database}, by ${d.secret}`, changed: changed(d.secret), action: { label: "New password", href: `#/databases/${encodeURIComponent(d.database)}` } })),
    ...r.links.map((l) => ({ id: `link ${l.app}/${l.environment}`, what: "Private service" as const, name: `${l.app}/${l.environment}`, action: { label: "The link", href: `#/network/links/${encodeURIComponent(l.app)}/${encodeURIComponent(l.environment)}` } })),
  ];
}

// ---- What needs attention

export interface Attention { now: Item[]; later: Item[]; unknown: Item[] }

export function attention(machines: Machine[], envs: EnvSecurity[]): Attention {
  const now: Item[] = [], later: Item[] = [], unknown: Item[] = [];
  for (const e of envs) {
    // One that's being deployed clean needs nobody
    if (e.inQuarantine !== "on") continue;
    const q = e.quarantine?.quarantine;
    const left = q?.nodes.filter((n) => !n.done).map((n) => n.server) ?? [];
    const title = left.length ? `isn't in quarantine on ${list(left)} yet` : q && !q.routes_done ? "is in quarantine, but its hostnames may still answer" : "is in quarantine";
    now.push({
      id: `quarantine ${nameOf(e)}`, level: envState(e, [])!.level, subject: nameOf(e), title,
      detail: [q?.reason, left.length ? `Docktrine finishes it when ${list(left)} can be reached` : ""].filter((x) => !!x).map((x) => sentence(x!)).join(" "),
      action: { label: "Quarantine", href: envHref(e.app, e.env) },
    });
  }
  for (const m of machines) for (const c of runsOf(m)) {
    if (c.status === "looser") now.push({
      id: `looser ${m.name} ${c.name}`, level: critical(c) ? "bad" : "warn", subject: appOf(c), title: critical(c) ? "has a way to its node that it wasn't given" : "runs with more than it was deployed with",
      detail: `${c.name} on ${m.name} ${list(c.more)}.`, action: { label: "Look at it", href: containerHref(m.name, c.name) },
    });
  }
  for (const e of envs) if (e.view?.trial?.state === "failed" && !quarantined(e.inQuarantine)) {
    now.push({ id: `trial ${nameOf(e)}`, level: "bad", subject: nameOf(e), title: "is stuck between two profiles", detail: e.view.trial.message ?? "", action: { label: "The try", href: envHref(e.app, e.env) } });
  }
  const asked = machines.filter((m) => m.checks && !errorOf(m));
  for (const m of asked) for (const c of checksOf(m)) {
    if (c.status === "failed") now.push({ id: `${m.name} ${c.id}`, level: "bad", subject: machineName(m.name), title: c.title, detail: c.detail ?? "", action: { label: "What to do", href: machineHref(m.name) } });
  }
  // The same warning on several machines is one thing to do. A check's id
  // isn't enough: one may have several things to say
  const same = new Map<string, { c: MachineCheck; on: Machine[]; details: Set<string> }>();
  for (const m of asked) for (const c of checksOf(m)) if (c.status === "warning") {
    const key = `${c.id}: ${c.title}`;
    const x = same.get(key) ?? { c, on: [], details: new Set<string>() };
    x.on.push(m);
    x.details.add(c.detail ?? "");
    same.set(key, x);
  }
  for (const [key, { c, on, details }] of same) {
    later.push({
      // What differs from one to the next is on their own pages
      id: on.length > 1 ? key : `${on[0].name} ${c.id}`, level: "warn", title: c.title, detail: details.size === 1 ? (c.detail ?? "") : "",
      on: on.map((m) => ({ label: machineName(m.name), href: machineHref(m.name) })),
      action: on.length > 1 ? { label: "Nodes", href: "#/security/nodes" } : (checkAction(on[0], c) ?? { label: "What to do", href: machineHref(on[0].name) }),
    });
  }
  for (const m of machines) {
    const foreign = runsOf(m).filter((c) => c.status === "foreign" && !c.accepted);
    if (foreign.length) later.push({
      id: `foreign ${m.name}`, level: "warn", subject: m.name, title: `has ${count(foreign.length, "container")} of someone else's that ${foreign.length === 1 ? "reaches" : "reach"} it`,
      detail: `${list(foreign.map((c) => c.name))}. Accept what belongs there.`, action: { label: foreign.length === 1 ? "Look at it" : "Look at them", href: foreign.length === 1 ? containerHref(m.name, foreign[0].name) : machineHref(m.name) },
    });
    const its = { label: "Its checks", href: machineHref(m.name) };
    const error = errorOf(m);
    if (error) unknown.push({ id: `error ${m.name}`, level: "off", subject: machineName(m.name), title: "couldn't be asked", detail: sentence(error), action: its });
    else {
      for (const c of checksOf(m)) if (c.status === "unknown") unknown.push({ id: `${m.name} ${c.id}`, level: "off", subject: machineName(m.name), title: c.title, detail: c.detail ?? "", action: its });
      const runs = runsError(m);
      if (runs) unknown.push({ id: `runs ${m.name}`, level: "off", subject: m.name, title: "couldn't say what runs there", detail: sentence(runs), action: its });
    }
  }
  const apps = { label: "Apps", href: "#/security/apps" };
  const unread = envs.filter((e) => e.error).map(nameOf);
  if (unread.length) unknown.push({ id: "unread", level: "off", title: `What ${count(unread.length, "app")} may do couldn't be read`, detail: `${list(unread)}.`, action: apps });
  // Stacks from before the upgrade: said by their nodes, or by a minimum
  // that can't be compared
  const before = [...new Set([
    ...envs.filter((e) => e.view?.nodes.some((n) => n.unknown)).map(nameOf),
    ...machines.flatMap(runsOf).filter((c) => c.status === "unknown" && c.app).map(appOf),
  ])].sort();
  if (before.length) unknown.push({ id: "before", level: "off", title: `What ${count(before.length, "app")} may do isn't recorded yet`, detail: `${list(before)}: deployed before Docktrine kept it. The next deploy does.`, action: apps });
  const bad = (i: Item) => (i.level === "bad" ? 0 : 1);
  return { now: now.sort((a, b) => bad(a) - bad(b)), later, unknown };
}

// The security alerts in words, for the dashboard; undefined for other kinds
export function alertItem(a: AlertRow, mayLook: (node: string) => boolean): Omit<Item, "id"> | undefined {
  const at = a.subject.lastIndexOf(" ");
  const [first, last] = [a.subject.slice(0, at), a.subject.slice(at + 1)];
  if (at < 1) return;
  const level = a.severity === "critical" ? "bad" : "warn";
  if (a.kind === LOOSER) {
    const [app, env = ""] = last.split("/");
    return {
      level, subject: last, title: level === "bad" ? "has a way to its node that it wasn't given" : "runs with more than it was deployed with", detail: a.message,
      action: { label: "Look at it", href: mayLook(first) ? machineHref(first) : envHref(app, env) },
    };
  }
  if (a.kind === NODE) {
    const gateway = first === "the gateway";
    return { level: "bad", subject: gateway ? "The gateway" : first, title: "has a serious security problem", detail: a.message, action: { label: "What to do", href: machineHref(gateway ? "" : first) } };
  }
}
