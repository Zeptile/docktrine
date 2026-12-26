// What the screens say about profiles, checks and trials. No markup and
// nothing made up: step 16 can take this over into $lib.
import type { SecurityProfile } from "$lib/api";
import type { Level } from "$lib/components/ui/state";
import { MACHINES, envHref, machineHref, machineName, nameOf, type Env, type Machine, type MachineCheck, type Profile, type Trial } from "./data";

export const PROFILES: { id: Profile; label: string; text: string }[] = [
  { id: "docker", label: "Docker's own settings", text: "Everything Docker gives a container by default: sudo works, and nothing limits its processes." },
  { id: "default", label: "Default", text: "No new privileges, so sudo is refused; no raw network access; up to 2048 processes. Nearly every image runs like this." },
  { id: "strict", label: "Strict", text: "No capabilities, a read-only filesystem, up to 1024 processes, and never root unless you say so. Many images need a setting or two." },
];
export const rank = (p: string) => PROFILES.findIndex((x) => x.id === p);

export const list = (items: string[]) => (items.length < 2 ? (items[0] ?? "") : `${items.slice(0, -1).join(", ")} and ${items[items.length - 1]}`);
export const count = (n: number, one: string, many = `${one}s`) => `${n} ${n === 1 ? one : many}`;
export const capital = (s: string) => s.charAt(0).toUpperCase() + s.slice(1);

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

// One service of a stack: what it doesn't set is the stack's
export function ofService(s: SecurityProfile, service: string): SecurityProfile {
  const own = s.services?.[service];
  const { services: _, ...stack } = s;
  return own ? { ...own, profile: own.profile || s.profile, sandbox: own.sandbox ?? s.sandbox } : stack;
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
  const own = Object.entries(s.services ?? {});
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

// A trial's advice, as "writable: [/run]", put into what was tried
export function withAdvice(s: SecurityProfile, add: string): SecurityProfile {
  const next = { ...s };
  for (const [, key, value] of add.matchAll(/(\w+): (\[[^\]]*\]|[^,]+)/g)) {
    const items = value.replace(/^\[|\]$/g, "").split(/,\s*/).filter(Boolean);
    if (key === "writable") next.writable = [...new Set([...(s.writable ?? []), ...items])];
    if (key === "cap_add") next.cap_add = [...new Set([...(s.cap_add ?? []), ...items])];
    if (key === "user" || key === "profile") next[key] = items[0].replace(/"/g, "");
    if (key === "pids") next.pids = Number(items[0]);
  }
  return next;
}

export const trialActive = (t?: Trial) => !!t && ["deploying", "watching", "going_back"].includes(t.state);
export function trialState(t: Trial): { level: Level; text: string } {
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

// ---- Checks

export const LEVEL: Record<MachineCheck["status"], Level> = { failed: "bad", warning: "warn", unknown: "off", ok: "ok" };
const ORDER: MachineCheck["status"][] = ["failed", "warning", "unknown", "ok"];
export const worstFirst = (cs: MachineCheck[]) => [...cs].sort((a, b) => ORDER.indexOf(a.status) - ORDER.indexOf(b.status));

export function machineState(m: Machine): { level: Level; text: string; note: string } {
  const n = (s: MachineCheck["status"]) => m.checks.filter((c) => c.status === s).length;
  if (m.error) return { level: "off", text: "Not known", note: "It couldn't be asked" };
  const [failed, warned, unknown] = [n("failed"), n("warning"), n("unknown")];
  const note = [failed && warned ? `${warned} to improve` : "", unknown ? `${unknown} not known` : ""].filter(Boolean).join(", ");
  if (failed) return { level: "bad", text: `${failed} serious`, note };
  if (warned) return { level: "warn", text: `${warned} to improve`, note };
  if (unknown) return { level: "off", text: `${unknown} not known`, note: "" };
  return { level: "ok", text: "All fine", note: "" };
}

// The lamp beside its name: also what runs there counts
export const machineLevel = (m: Machine): Level => (m.containers.some((c) => c.critical) ? "bad" : machineState(m).level);

// What Docktrine does itself about a check: a button instead of the text
export function checkAction(m: Machine, c: MachineCheck): { label: string; href: string } | undefined {
  if (c.status === "ok" || m.error) return;
  if (c.id === "host-ports") return { label: "Close them", href: machineHref(m, "ports") };
  if (c.id === "minimum") return { label: m.minimum === "docker" ? "Set one" : "What's below", href: machineHref(m, "minimum") };
  if (c.id === "ingress") return { label: "Install it again", href: "#/nodes" };
}

// ---- Environments

export function envState(e: Env): { level: Level; text: string } | undefined {
  if (e.quarantine) {
    if (e.quarantine.deployment) return { level: "busy", text: "Quarantine, being lifted" };
    return e.quarantine.nodes.every((n) => n.done) && e.quarantine.routes_done ? { level: "warn", text: "In quarantine" } : { level: "bad", text: "In quarantine, not everywhere" };
  }
  const looser = looserOf(e);
  if (looser) return looser.critical ? { level: "bad", text: "Has a way to its node it wasn't given" } : { level: "warn", text: "Runs with more than deployed" };
  if (e.trial?.state === "failed" || trialActive(e.trial)) return trialState(e.trial!);
}
export const looserOf = (e: Env) => MACHINES.flatMap((m) => m.containers).find((c) => c.status === "looser" && c.app === nameOf(e));

export function minimumState(n: Env["nodes"][number], minimum: Profile): { level: Level; text: string; note: string } {
  if (n.unknown) return { level: "off", text: "Not known", note: "Its next deploy tells" };
  if (minimum === "docker") return { level: "off", text: "No minimum", note: "" };
  return n.below.length ? { level: "warn", text: "Below it", note: capital(list(n.below)) } : { level: "ok", text: "Within it", note: "" };
}

// ---- What needs attention

export interface Item {
  id: string;
  level: Level;
  // Whose it is; a finding of several machines has them in on
  subject?: string;
  title: string;
  detail: string;
  on?: { label: string; href: string }[];
  action: { label: string; href: string };
}
export interface Attention { now: Item[]; later: Item[]; unknown: Item[] }

export function attention(machines: Machine[], envs: Env[]): Attention {
  const now: Item[] = [], later: Item[] = [], unknown: Item[] = [];
  for (const e of envs) {
    const name = nameOf(e);
    const q = e.quarantine;
    // One that's being deployed clean needs nobody
    if (!q || q.deployment) continue;
    const left = q.nodes.filter((n) => !n.done).map((n) => n.server);
    const s = envState(e)!;
    now.push({
      id: `quarantine ${name}`, level: s.level, subject: name, title: s.level === "bad" ? `isn't in quarantine on ${list(left)} yet` : "is in quarantine",
      detail: [q.reason, left.length ? `Docktrine finishes it when ${list(left)} can be reached` : ""].filter(Boolean).join(". ") + (q.reason || left.length ? "." : ""),
      action: { label: "Quarantine", href: envHref(name) },
    });
  }
  for (const m of machines) for (const c of m.containers) {
    // Either has an alert open
    if (c.status === "looser") now.push({
      id: `looser ${c.name}`, level: c.critical ? "bad" : "warn", subject: c.app, title: c.critical ? "has a way to its node that it wasn't given" : "runs with more than it was deployed with",
      detail: `${c.name} on ${m.name} ${list(c.more)}.`, action: { label: "Look at it", href: machineHref(m, `container-${c.name}`) },
    });
  }
  for (const e of envs) if (e.trial?.state === "failed") now.push({ id: `trial ${nameOf(e)}`, level: "bad", subject: nameOf(e), title: "is stuck between two profiles", detail: e.trial.message ?? "", action: { label: "The try", href: envHref(nameOf(e)) } });
  for (const m of machines) if (!m.error) for (const c of m.checks) {
    if (c.status === "failed") now.push({ id: `${m.name} ${c.id}`, level: "bad", subject: machineName(m), title: c.title, detail: c.detail ?? "", action: { label: "What to do", href: machineHref(m) } });
  }
  // The same warning on several machines is one thing to do
  const same = new Map<string, { c: MachineCheck; on: Machine[] }>();
  const key = (c: MachineCheck) => `${c.id}: ${c.title}`;
  for (const m of machines) if (!m.error) for (const c of m.checks) if (c.status === "warning") {
    const x = same.get(key(c)) ?? { c, on: [] };
    x.on.push(m);
    same.set(key(c), x);
  }
  for (const { c, on } of same.values()) {
    later.push({
      id: on.length > 1 ? c.id : `${on[0].name} ${c.id}`, level: "warn", title: c.title, detail: on.length > 1 && /^The node runs/.test(c.detail ?? "") ? "" : (c.detail ?? ""),
      on: on.map((m) => ({ label: machineName(m), href: machineHref(m) })),
      action: on.length > 1 ? { label: "Nodes", href: "#/security/nodes" } : (checkAction(on[0], c) ?? { label: "What to do", href: machineHref(on[0]) }),
    });
  }
  for (const m of machines) {
    const foreign = m.containers.filter((c) => c.status === "foreign" && !c.accepted);
    if (foreign.length) later.push({
      id: `foreign ${m.name}`, level: "warn", subject: m.name, title: `has ${count(foreign.length, "container")} of someone else's that ${foreign.length === 1 ? "reaches" : "reach"} it`,
      detail: `${list(foreign.map((c) => c.name))}. Accept what belongs there.`, action: { label: "Look", href: machineHref(m) },
    });
    if (m.error) unknown.push({ id: `error ${m.name}`, level: "off", subject: machineName(m), title: "couldn't be asked", detail: `${m.error}.`, action: { label: "Its checks", href: machineHref(m) } });
    else for (const c of m.checks) if (c.status === "unknown") unknown.push({ id: `${m.name} ${c.id}`, level: "off", subject: machineName(m), title: c.title, detail: c.detail ?? "", action: { label: "Its checks", href: machineHref(m) } });
  }
  const before = envs.filter((e) => e.nodes.some((n) => n.unknown)).map(nameOf);
  if (before.length) unknown.push({ id: "before", level: "off", title: `What ${count(before.length, "stack")} may do isn't recorded yet`, detail: `${list(before)}: deployed before Docktrine kept it. The next deploy does.`, action: { label: "Apps", href: "#/security/apps" } });
  const bad = (i: Item) => (i.level === "bad" ? 0 : 1);
  return { now: now.sort((a, b) => bad(a) - bad(b)), later, unknown };
}
