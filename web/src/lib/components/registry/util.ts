import type { RegistryImageScan, RegistryTag } from "../../api";

// Running tags first, then the latest pushed
export function sortTags(tags: RegistryTag[]): RegistryTag[] {
  const running = (t: RegistryTag) => (t.used_by.length ? 0 : 1);
  return [...tags].sort((a, b) => running(a) - running(b) || Date.parse(b.pushed_at) - Date.parse(a.pushed_at));
}

// The tags matching every word: in the image's name, its digest, who
// pushed it or where it runs
export function matchTags(tags: RegistryTag[], query: string): RegistryTag[] {
  const words = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (!words.length) return tags;
  return tags.filter((t) => {
    const text = [`${t.repo}:${t.tag}`, t.digest, t.pushed_by, ...t.used_by].join(" ").toLowerCase();
    return words.every((w) => text.includes(w));
  });
}

export interface ScanPart {
  text: string;
  tone: "bad" | "warn" | "ok" | "idle";
}

// What scanning found in a tag, worst first; at most the two that matter
export function scanParts(s?: RegistryImageScan): ScanPart[] {
  if (!s) return [{ text: "-", tone: "idle" }];
  if (!s.scanned) return [s.failed ? { text: "Couldn't be scanned", tone: "warn" } : { text: "Not scanned yet", tone: "idle" }];
  const parts: ScanPart[] = [];
  if (s.exploited) parts.push({ text: `${s.exploited} exploited`, tone: "bad" });
  if (s.critical) parts.push({ text: `${s.critical} critical`, tone: "bad" });
  if (s.high) parts.push({ text: `${s.high} high`, tone: "warn" });
  if (parts.length) return parts.slice(0, 2);
  const rest = s.medium + s.low + s.unknown;
  return [rest ? { text: `${rest} minor`, tone: "idle" } : { text: "None found", tone: "ok" }];
}

// All of it, for the tooltip
export function scanTitle(s?: RegistryImageScan): string {
  if (!s) return "Not an image, or scanning is off";
  const lines: string[] = [];
  if (s.scanned) {
    lines.push(`${s.critical} critical, ${s.high} high, ${s.medium} medium, ${s.low} low${s.unknown ? `, ${s.unknown} unknown` : ""}`);
    if (s.exploited) lines.push(`${s.exploited} known to be exploited in the wild`);
  }
  if (s.scanned && s.scanned < s.images) lines.push(`${s.scanned} of ${s.images} platforms scanned`);
  if (s.error) lines.push(`Last scan failed: ${s.error}`);
  return lines.join("\n") || "Images are scanned after they're pushed";
}
