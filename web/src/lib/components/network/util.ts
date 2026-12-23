// The Network page's nodes: members of the WireGuard network and Docktrine's
// own list of nodes, as one row each.
import type { MemberStatus, NetworkMember, Server } from "../../api";

export interface NodeRow {
  name: string;
  // None: Docktrine deploys to it, but it isn't on the network
  member?: NetworkMember;
  // None: not among the nodes this person may see
  server?: Server;
}

export const tabs = ["links", "devices"] as const;
export type Tab = "" | (typeof tabs)[number];

// Trouble first, then by name; nodes off the network last
const ORDER: MemberStatus[] = ["down", "stale", "joining", "leaving"];
function rank(r: NodeRow) {
  if (!r.member) return ORDER.length + 1;
  const i = ORDER.indexOf(r.member.status);
  return i < 0 ? ORDER.length : i;
}

export function nodeRows(members: NetworkMember[], servers: Server[]): NodeRow[] {
  const rows = new Map<string, NodeRow>();
  for (const m of members) if (m.kind === "node" && m.server) rows.set(m.server, { name: m.server, member: m });
  for (const s of servers) rows.set(s.name, { ...rows.get(s.name), name: s.name, server: s });
  return [...rows.values()].sort((a, b) => rank(a) - rank(b) || a.name.localeCompare(b.name));
}

export function light(status: MemberStatus): string {
  return status === "up" ? "light-live" : status === "down" ? "light-failed" : status === "asleep" ? "light-off" : "light-deploying";
}

export function tone(status: MemberStatus): string {
  return status === "up" ? "text-success" : status === "down" ? "text-destructive" : status === "asleep" ? "text-muted-foreground" : "text-warning";
}

// What a status means (docs/network.md)
export const statusHelp: Record<MemberStatus, string> = {
  up: "It answered the gateway in the last 3 minutes.",
  stale: "Nothing heard for over 3 minutes. After 10 it counts as down.",
  down: "Nothing heard for over 10 minutes. There's an alert until it's back.",
  asleep: "Away, which is fine for an intermittent node: no alert.",
  joining: "Waiting for its first handshake.",
  leaving: "On its way off the network.",
};

export const nodeHref = (name: string) => `#/network/nodes/${encodeURIComponent(name)}`;
