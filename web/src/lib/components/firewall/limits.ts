// A route's rate limits as forms edit them, kept apart from the components
// so they can be tested. The server checks them again.
import type { FirewallMode, RateLimit } from "../../api";

export type LimitUnit = "s" | "m" | "h";

// One limit in the form
export interface LimitRow {
  path: string;
  methods: string;
  requests: string;
  per: string;
  unit: LimitUnit;
  mode: FirewallMode;
}

export const UNITS: { id: LimitUnit; label: string; seconds: number }[] = [
  { id: "s", label: "seconds", seconds: 1 },
  { id: "m", label: "minutes", seconds: 60 },
  { id: "h", label: "hours", seconds: 3600 },
];

export const MAX_LIMITS = 20;

// The server's sign-in preset (lb.PresetSignIn), filled in here so it can
// be changed before it's saved
export const signInRow = (): LimitRow => ({ path: "/login", methods: "POST", requests: "10", per: "1", unit: "m", mode: "block" });

// Logging first: what people do on the rest of an app isn't known
export const newRow = (): LimitRow => ({ path: "", methods: "", requests: "300", per: "1", unit: "m", mode: "detect" });

// Go's "1h30m0s" → 5400; NaN when it isn't one
export function seconds(per: string): number {
  if (!/^(\d+(\.\d+)?(h|m|s|ms))+$/.test(per)) return NaN;
  let n = 0;
  for (const [, v, u] of per.matchAll(/(\d+(?:\.\d+)?)(ms|h|m|s)/g)) n += Number(v) * { h: 3600, m: 60, s: 1, ms: 0.001 }[u as "h" | "m" | "s" | "ms"];
  return n;
}

// The largest unit that keeps it whole: "1m0s" → 1 minute, "1m30s" → 90 seconds
function split(per: string): { per: string; unit: LimitUnit } {
  const n = seconds(per);
  const unit = [...UNITS].reverse().find((u) => n >= u.seconds && n % u.seconds === 0) ?? UNITS[0];
  return { per: String(n / unit.seconds), unit: unit.id };
}

export function toRows(limits: RateLimit[] = []): LimitRow[] {
  return limits.map((l) => ({
    path: l.path ?? "", methods: l.methods?.join(", ") ?? "", requests: String(l.requests), ...split(l.per), mode: l.mode,
  }));
}

// The rows as the API takes them; a string says what's wrong with one
export function fromRows(rows: LimitRow[]): RateLimit[] | string {
  const out: RateLimit[] = [];
  for (const r of rows) {
    const path = r.path.trim();
    const name = path || "every path";
    if (path && !path.startsWith("/")) return `The limit's path "${path}" must start with /`;
    const requests = Number(r.requests);
    if (!Number.isInteger(requests) || requests < 1 || requests > 1_000_000) return `The limit on ${name} needs a number of requests, 1 to 1,000,000`;
    const per = Number(r.per) * UNITS.find((u) => u.id === r.unit)!.seconds;
    if (!(per >= 1 && per <= 86_400)) return `The limit on ${name} counts over 1 second to 24 hours`;
    const methods = r.methods.split(/[\s,]+/).filter(Boolean).map((m) => m.toUpperCase());
    out.push({ ...(path ? { path } : {}), ...(methods.length ? { methods } : {}), requests, per: `${Number(r.per)}${r.unit}`, mode: r.mode });
  }
  return out;
}

// "POST /login: 10 a minute"
export function describeLimit(l: RateLimit): string {
  const { per, unit } = split(l.per);
  const u = UNITS.find((x) => x.id === unit)!.label;
  const where = [l.methods?.join(", "), l.path || "every path"].filter(Boolean).join(" ");
  return `${where}: ${l.requests.toLocaleString("en")} ${per === "1" ? `${unit === "h" ? "an" : "a"} ${u.slice(0, -1)}` : `in ${per} ${u}`}`;
}

export const MODE_TEXT: Record<FirewallMode, string> = { off: "off", detect: "only logged", block: "blocked" };
