import type { FindingCounts, FindingsHead, ScannerStatus } from "../../api";

export const sevClass: Record<string, string> = {
  CRITICAL: "text-destructive",
  HIGH: "text-warning",
  MEDIUM: "text-amber",
  LOW: "text-muted-foreground",
  UNKNOWN: "text-muted-foreground",
};

// An EPSS score as a percentage, small ones with a decimal
export function epss(score: number): string {
  const pct = score * 100;
  return pct >= 10 ? `${Math.round(pct)}%` : `${pct.toFixed(1)}%`;
}

export function countsLine(c: FindingCounts): string {
  const parts = [`${c.critical} critical`, `${c.high} high`, `${c.medium} medium`, `${c.low} low`];
  return parts.join(", ");
}

// Where KEV and EPSS stand, in a sentence
export function feedsLine(h: FindingsHead): string {
  const f = h.feeds;
  if (!f || !f.fetched_at) {
    return f?.error
      ? `No exploitation data: CISA KEV and EPSS couldn't be fetched (${f.error}).`
      : "No exploitation data yet: CISA KEV and EPSS are fetched once a day.";
  }
  let s = `Exploitation data from CISA KEV ${f.kev_version ?? ""} and EPSS of ${(f.epss_date ?? "").slice(0, 10)}.`;
  if (f.error) s += ` The last fetch failed: ${f.error}.`;
  return s;
}

// The scanner's state in a few words, and how it's doing
export function scannerLine(s: ScannerStatus): { text: string; tone: "ok" | "run" | "bad" | "idle" } {
  const n = (k: number) => `${k} image${k === 1 ? "" : "s"}`;
  if (s.running) return { text: s.db_updated_at ? `Scanning: ${s.scanned} of ${n(s.images)} done` : "Fetching the vulnerability database", tone: "run" };
  if (s.db_error && !s.db_updated_at) return { text: "Nothing is scanned: the vulnerability database couldn't be fetched", tone: "bad" };
  if (s.db_error) return { text: "The vulnerability database couldn't be updated, so scans use an older one", tone: "bad" };
  if (s.failed) return { text: `${n(s.failed)} couldn't be scanned`, tone: "bad" };
  if (!s.images) return { text: "No images in the registry yet", tone: "idle" };
  if (s.scanned < s.images) return { text: `${s.scanned} of ${n(s.images)} scanned`, tone: "idle" };
  return { text: s.images === 1 ? "The registry's image is scanned" : `All ${n(s.images)} in the registry are scanned`, tone: "ok" };
}
