// What the update notice shows, from how the looks at /system/notice went
import type { SystemNotice } from "./api";

// quiet: nothing to say. soon: Docktrine is about to stop. down: it stopped
// for the update. back: it runs again, so the page should load anew
export type Phase = "quiet" | "soon" | "down" | "back";

export interface State {
  phase: Phase;
  // When the Docktrine that this page was talking to started
  started?: string;
  stopsAt?: string;
  // Looks in a row without an answer
  missed: number;
}

export const initial: State = { phase: "quiet", missed: 0 };

// Without an answer this often it's down, whatever this computer's clock says
const MISSED = 10;

// next takes the notice, or null when Docktrine didn't answer, and the time.
export function next(s: State, notice: SystemNotice | null, now: number): State {
  if (!notice) {
    const missed = s.missed + 1;
    // Before its time to stop it's the connection, and people may be saving
    const due = !!s.stopsAt && now >= new Date(s.stopsAt).getTime();
    return { ...s, missed, phase: s.phase === "soon" && (due || missed >= MISSED) ? "down" : s.phase };
  }
  const announced = s.phase === "soon" || s.phase === "down";
  if (announced && s.started && notice.started_at !== s.started) {
    // The new release answers a moment before the updater says it's done
    return { ...s, missed: 0, phase: notice.updating ? "down" : "back" };
  }
  // The same one still runs: it hasn't stopped yet, or the update was called
  // off, and what people were doing is still there
  return { phase: notice.updating ? "soon" : "quiet", started: notice.started_at, stopsAt: notice.stops_at, missed: 0 };
}
