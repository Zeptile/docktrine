// What the update notice shows, from how the last look at /system/notice went
import type { SystemNotice } from "./api";

// quiet: nothing to say. soon: Docktrine is about to stop. down: it stopped
// for the update. back: it answers again, so the page should load anew
export type Phase = "quiet" | "soon" | "down" | "back";

// next takes the notice, or null when Docktrine didn't answer. Without a
// notice before it, no answer says nothing about an update.
export function next(phase: Phase, notice: SystemNotice | null): Phase {
  if (!notice) return phase === "soon" ? "down" : phase;
  // The new release answers a moment before the updater says it's done
  if (notice.updating) return phase === "down" ? "down" : "soon";
  return phase === "down" ? "back" : "quiet";
}
