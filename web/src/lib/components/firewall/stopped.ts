import { api, type FirewallMode } from "$lib/api";

// What a route's firewall stopped in the last 24 hours: blocked in block
// mode, would have in detect. null when it isn't known.
export async function stoppedLastDay(route: number, mode: FirewallMode): Promise<number | null> {
  if (mode === "off") return null;
  try {
    const since = new Date(Date.now() - 24 * 3600_000).toISOString().replace(/\.\d+Z$/, "Z");
    const c = await api.firewall.counts("route", { route, since, action: mode === "block" ? "blocked" : "would_block" }, 1);
    return c.groups[0]?.events ?? 0;
  } catch {
    return null;
  }
}
