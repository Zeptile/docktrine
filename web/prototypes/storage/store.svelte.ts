// The made-up install on screen. What is changed lasts until a reload.
import type { Level, Running } from "$lib/components/ui/state";
import { INSTALLS, install, type InstallId } from "./data";
import { OWN, type AppData, type Destination, type Install, type StreamState } from "./model";

const query = new URLSearchParams(location.search);
export const which = (INSTALLS.find((i) => i.id === query.get("install"))?.id ?? "trouble") as InstallId;
// Shown in the phone's frame, or for pictures: without the prototype's bar
export const framed = query.has("frame");

export const s = $state<{ i: Install; ops: Record<string, Running & { log: string[] }> }>({ i: install(which), ops: {} });
export const may = () => !s.i.readonly;

export const go = (to: string) => void (location.hash = to);
export const plural = (n: number, one: string, many = `${one}s`) => `${n.toLocaleString("en")} ${n === 1 ? one : many}`;
export const now = () => new Date().toISOString();
export const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));
// On the page, by the last part of an address
export const enc = encodeURIComponent;

export const appOf = (a: { app: string; env: string }) => `${a.app}/${a.env}`;
export const appHref = (a: { app: string; env: string }, tab: string) => `#/apps/${enc(a.app)}/${enc(a.env)}/${tab}`;

// A change: each step takes a moment, then it's done
export async function run(subject: string, title: string, phases: string[], done: () => void, note?: string) {
  s.ops[subject] = { title, phases, at: 0, since: now(), note, log: [] };
  for (let at = 0; at < phases.length; at++) {
    s.ops[subject].at = at;
    s.ops[subject].log.push(`${new Date().toLocaleTimeString("en-GB")}  ${phases[at]}`);
    await sleep(1600);
  }
  delete s.ops[subject];
  done();
}

// Places
export const KIND = { local: "This machine's disk", node: "A node's disk", s3: "Outside S3", cluster: "The cluster" } as const;
export const destination = (name: string) => s.i.destinations.find((d) => d.name === name);
export const where = (d: Destination) => (d.kind === "s3" ? `${d.address!.replace("https://", "")}/${d.bucket}${d.prefix ? `/${d.prefix}` : ""}` : d.kind === "cluster" ? `${s.i.cluster?.nodes.length} nodes, three copies` : d.kind === "node" ? `${d.node}, ${d.path}` : d.path!);
export const placeName = (place: string, node: string) => (place === OWN ? node : place);
export const destinationState = (d: Destination): { level: Level; text: string } =>
  ({ ok: { level: "ok", text: "works" }, checking: { level: "busy", text: "checking" }, failing: { level: "bad", text: "doesn't work" }, removing: { level: "busy", text: "being removed" } } as const)[d.state];
// Still there when the node of an app is gone
export const offNode = (place: string, node: string) => place !== OWN && destination(place)?.node !== node && !(destination(place)?.kind === "local" && node === "gateway");

// Backups
export const good = (a: AppData) => a.backups.filter((b) => b.copies.some((c) => c.state === "ok"));
export const newest = (a: AppData) => good(a)[0];
export const newestAway = (a: AppData) => a.backups.find((b) => b.copies.some((c) => c.state === "ok" && offNode(c.place, a.node)));
export function backupState(a: AppData): { level: Level; text: string; note?: string } {
  const last = a.backups[0];
  if (a.destroyed) return { level: "off", text: "destroyed", note: "Its backups are kept until you delete them" };
  if (!last) return { level: "warn", text: "no backup yet" };
  const failed = last.copies.find((c) => c.state === "failed");
  if (failed) return { level: "bad", text: "the last one failed", note: `To ${placeName(failed.place, a.node)}` };
  if (last.copies.some((c) => c.state === "running")) return { level: "busy", text: "being backed up" };
  if (!a.places.some((p) => offNode(p, a.node))) return { level: "warn", text: "only on its node" };
  return { level: "ok", text: "fine" };
}

// Streams
const STREAM: Record<StreamState, { level: Level; text: string }> = {
  ok: { level: "ok", text: "up to date" }, first: { level: "busy", text: "first copy" }, behind: { level: "warn", text: "behind" },
  filling: { level: "bad", text: "fills the disk" }, failing: { level: "bad", text: "stopped" },
};
export const streamState = (state: StreamState) => STREAM[state];
const worse: StreamState[] = ["filling", "failing", "behind", "first", "ok"];
export const worst = (a: AppData) => [...a.sqlite!.files].sort((x, y) => worse.indexOf(x.state) - worse.indexOf(y.state))[0];

// What has to hold before Docktrine's copy is called safe
export function safety(i: Install) {
  const c = i.self;
  if (!c) return null;
  const test = c.tests[0];
  const fresh = !!test?.ok && Date.now() - new Date(test.at).getTime() < 2 * 86_400_000;
  return [
    ...(i.shut ? [{ id: "shut", ok: false, title: "Another gateway is in charge", detail: "This one sends nothing any more." }] : []),
    { id: "test", ok: fresh, title: fresh ? "A test restore passed in the last 2 days" : test && !test.ok ? "The last test restore failed" : "No test restore in the last 2 days", detail: test?.message },
    { id: "sent", ok: !c.waiting, title: c.waiting ? `Changes wait for ${c.waiting}` : "Every change was sent" },
    { id: "place", ok: true, title: `${c.destination} isn't on this machine` },
    { id: "kit", ok: !!c.kit && !c.kit.changed.length, title: !c.kit ? "There is no recovery kit" : c.kit.changed.length ? "The recovery kit is out of date" : "The recovery kit is current", detail: c.kit?.changed.length ? `Changed since: ${c.kit.changed.join(", ").toLowerCase()}.` : c.kit ? undefined : "Without it nobody can open the copy." },
  ];
}
// Broken, and not only something for a person to renew
export const broken = (i: Install) => !!safety(i)?.some((c) => !c.ok && c.id !== "kit" && !(c.id === "test" && !i.self!.tests.length));
export const safe = (i: Install) => !!safety(i)?.every((c) => c.ok);
