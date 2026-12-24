// What the Databases pages say of a managed database: how it is in a word,
// what's wrong and where that's solved, and what is being done to it. The
// API answers with facts; the words are here, in one place for every page.
import type { DatabaseDetails, DatabaseLink, DatabaseUser, DatabaseOperation, DatabaseStatus, ManagedDatabase } from "./api";
import type { Level, Running } from "./components/ui/state";

// "start" and "remove" do it at once; the others are a tab or drawer of the
// database, or "new" with its settings filled in
export interface Action {
  label: string;
  to: string;
  // Who may: databases.manage, databases.destroy, or whoever sees it
  needs?: "databases.manage" | "databases.destroy";
}

export interface Problem {
  kind: "error" | "warning";
  title: string;
  text: string;
  actions: Action[];
}

export interface Summary {
  level: Level;
  // For the list: what's wrong, not "running"
  text: string;
  problems: Problem[];
  running?: Running & { id: number };
}

export const primary = (d: ManagedDatabase) => d.instances.find((i) => i.role === "primary");
export const statusOf = (d: Partial<Pick<DatabaseDetails, "status">> & ManagedDatabase): DatabaseStatus | undefined =>
  d.status?.find((s) => s.number === primary(d)?.number);

// With the minor version: what runs, or else what its image has
export function version(d: Partial<Pick<DatabaseDetails, "status">> & ManagedDatabase): string {
  return statusOf(d)?.health?.version ?? /:(\d+\.\d+)/.exec(d.image)?.[1] ?? d.version;
}

// Whether there is a server to have tabs for: not while it's created, nor
// when that failed or it was destroyed
export const usable = (d: ManagedDatabase) => !["creating", "failed", "destroying", "destroyed"].includes(d.state);

export const consumer = (l: { app: string; environment: string }) => `${l.app}/${l.environment}`;
export const linked = (d: DatabaseDetails) => d.links.filter((l) => l.state === "linked");

// "a", "a and b", "a, b and c"
export function names(list: string[]): string {
  return list.length < 2 ? (list[0] ?? "") : `${list.slice(0, -1).join(", ")} and ${list[list.length - 1]}`;
}

// An image's digest says nothing to a reader; the log keeps it
const short = (s: string) => s.replace(/@sha256:[0-9a-f]+/g, "");
const sentence = (s: string) => (s ? `${s[0].toUpperCase()}${short(s.slice(1)).replace(/[\s.]+$/, "")}.` : "");

// Why its name can't be used, as internal/managed's CheckName
export function nameProblem(name: string): string {
  if (name.length > 40) return "40 characters at most";
  if (!/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(name)) return "Lowercase letters, digits and dashes, starting and ending with a letter or digit";
  if (name.endsWith("-ro")) return "Names ending in -ro are for replicas";
  if (["options", "preflight", "new"].includes(name)) return `${name} can't be used as a name`;
  return "";
}

// Why a database in a server, or a user, can't be called so, as the driver
export function innerProblem(name: string): string {
  if (name.length > 60) return "60 characters at most";
  if (!/^[a-z0-9_][a-z0-9_-]*$/.test(name)) return "Lowercase letters, digits, dashes and underscores, not starting with a dash";
  if (["postgres", "template0", "template1", "public", "none"].includes(name) || /^(pg|docktrine)_/.test(name)) return `${name} is taken by PostgreSQL or Docktrine`;
  if (/_[ab]$/.test(name)) return "Names ending in _a or _b are for apps' sign-ins";
  return "";
}

export function mayWords(u: DatabaseUser): string {
  if (u.kind === "other") return "whatever it was given";
  return `${u.kind === "app" ? "own" : u.rights === "write" ? "read and write" : "read"} ${u.database ?? ""}`.trim();
}

// The settings that a form changes: from what is changed now and the form's
// rows. A row that was removed or emptied goes back to the preset
export function settingChanges(now: { name: string; value: string }[], rows: { name: string; value: string }[]): Record<string, string | null> {
  const out: Record<string, string | null> = {};
  const wanted = new Map(rows.filter((r) => r.name.trim()).map((r) => [r.name.trim().toLowerCase(), r.value.trim()]));
  for (const { name, value } of now) {
    const v = wanted.get(name);
    if (v !== value) out[name] = v || null;
  }
  for (const [name, value] of wanted) if (value && !now.some((s) => s.name === name)) out[name] = value;
  return out;
}

// What an operation did, does, or was to do
export function what(op: DatabaseOperation): string {
  const app = op.params.app ? consumer({ app: op.params.app, environment: op.params.environment ?? "" }) : "";
  const kept = op.params.delete_data ? " with its data" : ", data kept";
  const [done, doing] = {
    create: ["Created", "Creating it"],
    start: ["Started", "Starting it"],
    stop: ["Stopped", "Stopping it"],
    restart: ["Restarted", "Restarting it"],
    configure: op.params.changed?.length
      ? [`Settings changed: ${op.params.changed.join(", ")}`, `Changing settings: ${op.params.changed.join(", ")}`]
      : ["Memory and CPUs changed", "Changing memory and CPUs"],
    destroy: [`Destroyed${kept}`, `Destroying it${kept}`],
    link: [`Linked ${app}`, `Linking ${app}`],
    unlink: app ? [`Unlinked ${app}`, `Unlinking ${app}`] : ["Closed links of removed apps", "Closing links of removed apps"],
    rotate: [`New password for ${app}`, `Changing the password of ${app}`],
  }[op.kind];
  return op.status === "succeeded" ? done : doing;
}

export function opState(op: DatabaseOperation): { level: Level; text: string } {
  return {
    running: { level: "busy" as const, text: "running" },
    undoing: { level: "busy" as const, text: op.kind === "configure" ? "going back" : "cleaning up" },
    succeeded: { level: "ok" as const, text: "done" },
    failed: { level: "bad" as const, text: "failed" },
  }[op.status];
}

// Phases as steps someone recognizes; those with the same words are one
const steps: Partial<Record<DatabaseOperation["kind"], Record<string, string>>> = {
  create: {
    image: "Get PostgreSQL", network: "Make its volumes", volumes: "Make its volumes", init: "Make an empty cluster",
    publish: "Start it", container: "Start it", ready: "Wait until it answers",
  },
  start: { image: "Prepare", network: "Prepare", volumes: "Prepare", publish: "Start it", container: "Start it", ready: "Wait until it answers" },
  stop: { stop: "Stop it" },
  restart: { stop: "Stop it", image: "Start it", network: "Start it", volumes: "Start it", publish: "Start it", container: "Start it", ready: "Wait until it answers" },
  configure: { try: "Try them on an empty server", apply: "Apply them", ready: "Wait until it answers" },
  destroy: { stop: "Stop it", container: "Remove the server", network: "Remove the server", data: "Delete its data" },
  link: {
    image: "Check the server", network: "Check the server", volumes: "Check the server", publish: "Check the server",
    container: "Check the server", ready: "Check the server", access: "Make its database and user", open: "Let it through the firewall",
  },
  unlink: { open: "Close the firewall", access: "Turn off its user" },
  rotate: { password: "Set a new password", deploy: "Deploy the app", retire: "End the old password" },
};

// Without the time
const lastLine = (log: string) => short((log.trimEnd().split("\n").pop() ?? "").replace(/^\d\d:\d\d:\d\d /, ""));

export function progress(name: string, op: DatabaseOperation): Running & { id: number } {
  const title = what(op).replace(/\bit\b/, name);
  if (op.status === "undoing" && op.kind === "configure") {
    return { id: op.id, title: `Putting back the settings that ${name} had`, phases: ["Go back to the old settings"], at: 0, since: op.created_at, note: sentence(op.message ?? "") };
  }
  if (op.status === "undoing") {
    return { id: op.id, title: `Cleaning up after creating ${name} failed`, phases: ["Remove what was made"], at: 0, since: op.created_at, note: sentence(op.message ?? "") };
  }
  const phases: string[] = [];
  let at = 0;
  for (const p of op.phases ?? []) {
    const step = steps[op.kind]?.[p] ?? p;
    if (phases[phases.length - 1] !== step) phases.push(step);
    if (p === op.phase) at = phases.length - 1;
  }
  return { id: op.id, title, phases, at, since: op.created_at, note: lastLine(op.log) || undefined };
}

export function summary(d: ManagedDatabase & Partial<Pick<DatabaseDetails, "status" | "links" | "operations">>): Summary {
  const last = d.operations?.[0];
  const node = primary(d)?.server ?? "its node";
  const apps = (d.links ?? []).filter((l) => l.state === "linked").map(consumer);
  const problems: Problem[] = [];
  const start: Action = { label: "Start it", to: "start", needs: "databases.manage" };

  if (last && !last.finished_at) {
    const words = { creating: "being created", destroying: "being destroyed", running: "being changed" } as Record<string, string>;
    return { level: "busy", text: last.status === "undoing" ? opState(last).text : (words[d.state] ?? d.state), problems, running: progress(d.name, last) };
  }
  if (["creating", "starting", "stopping", "destroying"].includes(d.state)) {
    return { level: "busy", text: { creating: "being created", destroying: "being destroyed" }[d.state as string] ?? d.state, problems };
  }

  if (d.state === "failed") {
    problems.push({
      kind: "error", title: "It couldn't be created.", text: `${sentence(d.message ?? "")} Everything made so far was removed.`.trim(),
      actions: [{ label: "Try again", to: "new", needs: "databases.manage" }, { label: "Remove it from the list", to: "remove", needs: "databases.destroy" }],
    });
    return { level: "bad", text: "couldn't be created", problems };
  }

  // What went wrong last, until something else is done
  if (last?.status === "failed" && last.kind !== "create") {
    problems.push({
      kind: "warning", title: `${what(last).replace(/\bit\b/, d.name)} failed.`, text: sentence(last.message ?? ""),
      actions: [{ label: "See its log", to: `overview/op-${last.id}` }],
    });
  }
  const cant = apps.length ? `${names(apps)} can't use it until then. ` : "";
  if (d.state === "destroyed") {
    problems.push({
      kind: "warning", title: `Its container is gone, its data is still on ${node}.`,
      text: `Start it to have it back as it was. ${cant}Delete the data to free its room and the name.`,
      actions: [{ ...start, label: "Start it again" }, { label: "Delete the data", to: "settings/destroy", needs: "databases.destroy" }],
    });
    return { level: "off", text: "destroyed, data kept", problems };
  }
  if (d.state === "stopped") {
    problems.push({ kind: "warning", title: "It's stopped.", text: `Its data stays, and it starts when you say so. ${cant}`.trim(), actions: [start] });
    return { level: "off", text: "stopped", problems };
  }

  const logs: Action = { label: "See the logs", to: "logs" };
  const s = statusOf(d as DatabaseDetails);
  let bad = "";
  if (s?.container === "unknown") {
    bad = `${node} doesn't answer`;
    problems.unshift({ kind: "error", title: `${bad}.`, text: `It may still run, but Docktrine can't see it. ${sentence(s.error ?? "")}`.trim(), actions: [] });
  } else if (s?.container === "missing") {
    bad = "container gone";
    problems.unshift({ kind: "error", title: "Its container is gone.", text: `Starting it makes the container again, on the data that is still on ${node}. ${cant}`.trim(), actions: [start] });
  } else if (s && !s.healthy && s.container !== "running") {
    bad = s.container === "restarting" ? "keeps restarting" : "not running";
    problems.unshift({
      kind: "error", title: s.container === "restarting" ? "PostgreSQL keeps stopping." : "Its container isn't running.",
      text: `Nobody stopped it from here; the logs may say why. ${cant}`.trim(), actions: [start, logs],
    });
  } else if (s && !s.healthy) {
    bad = "doesn't answer";
    problems.unshift({ kind: "error", title: "PostgreSQL doesn't answer.", text: sentence(s.error ?? ""), actions: [logs] });
  }
  if (bad) return { level: "bad", text: bad, problems };
  if (problems.length) return { level: "warn", text: "last change failed", problems };
  return { level: "ok", text: "running", problems };
}

export function linkState(l: DatabaseLink): { level: Level; text: string; note: string } {
  const by = l.by ? ` by ${l.by}` : "";
  switch (l.state) {
    case "pending":
      return { level: "warn", text: "to approve", note: `Asked for${by}: a deploy with it in docktrine.yaml. Until it's approved the app doesn't have the secret` };
    case "approved":
      return { level: "ok", text: "approved", note: "Each preview gets a database of its own when it's deployed, deleted with it" };
    case "linking":
      return { level: "busy", text: "linking", note: "" };
    case "linked":
      return { level: "ok", text: "linked", note: l.old_password_works ? "The password before the last change still works, as the app may not have the new one. Change it again to finish" : "" };
    case "unlinking":
      return { level: "busy", text: "unlinking", note: "" };
    default:
      return l.dbname
        ? { level: "off", text: "unlinked", note: `Its data is still there${l.revoked ? ". Deploys don't link it again until someone does here" : ""}` }
        : { level: "off", text: "refused", note: "Deploys don't link it until someone does here" };
  }
}

// What's wrong first, then by name
const order: Record<Level, number> = { bad: 0, warn: 1, busy: 2, ok: 3, off: 4 };
export const byUrgency = <T extends { d: ManagedDatabase; s: Summary }>(a: T, b: T) =>
  order[a.s.level] - order[b.s.level] || a.d.name.localeCompare(b.d.name);
