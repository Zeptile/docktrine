// What the Bans tab shows and sends (GET /firewall/bans, and bans in PATCH
// /lb/settings).
import type { BanSettings } from "$lib/api";

// 24h0m0s → 24h, 10m0s → 10m
export const short = (d: string): string => d.replace(/^(\d+h)0m0s$/, "$1").replace(/m0s$/, "m");

// The settings in a sentence
export function describeBans(b: BanSettings): string {
  return `A visitor with ${b.hits} refused requests in ${short(b.window)} is banned for ${short(b.first)}, twice as long each time, up to ${short(b.longest)}.`;
}

export interface BanForm {
  enabled: boolean;
  hits: number | null;
  window: string;
  first: string;
  longest: string;
  allow: string;
  own: boolean;
}

export const toForm = (b: BanSettings): BanForm => ({
  enabled: b.enabled,
  hits: b.hits,
  window: short(b.window),
  first: short(b.first),
  longest: short(b.longest),
  allow: b.allow.map(plain).join("\n"),
  own: b.own_hostnames,
});

// One address without its /32 or /128
const plain = (cidr: string) => cidr.replace(cidr.includes(":") ? /\/128$/ : /\/32$/, "");

// The settings as the API takes them, or what's wrong with them
export function fromForm(f: BanForm): BanSettings | string {
  if (!f.hits || f.hits < 2) return "Refused requests: at least 2";
  for (const [name, v] of [["The time they're counted over", f.window], ["The first ban", f.first], ["The longest ban", f.longest]]) {
    if (!/^(\d+h)?(\d+m)?(\d+s)?$/.test(v.trim()) || !v.trim()) return `${name}: a time like 10m or 24h`;
  }
  return {
    enabled: f.enabled,
    hits: f.hits,
    window: f.window.trim(),
    first: f.first.trim(),
    longest: f.longest.trim(),
    allow: f.allow.split(/[\s,]+/).filter(Boolean),
    own_hostnames: f.own,
  };
}
