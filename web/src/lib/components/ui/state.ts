// How something is, in the colours of ui/State.svelte. Shared by the lamp
// alone (a page's header) and the lamp with its word.
export type Level = "ok" | "busy" | "warn" | "bad" | "off";

// As the lamps of app.css
export const lamp: Record<Level, string> = {
  ok: "light-live",
  busy: "light-deploying",
  warn: "light-deploying !animate-none",
  bad: "light-failed",
  off: "light-off",
};

export const tone: Record<Level, string> = { ok: "", busy: "text-warning", warn: "text-warning", bad: "text-destructive", off: "text-muted-foreground" };

// A change that's running, for ui/Progress.svelte
export interface Running {
  title: string;
  phases: string[];
  // The one it's at
  at: number;
  since: string;
  note?: string;
}
