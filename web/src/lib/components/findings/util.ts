import type { FindingCounts, FindingsHead } from "../../api";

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
