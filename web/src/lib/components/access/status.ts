import type { User } from "$lib/api";
import { timeAgo, timeUntil } from "$lib/format";

export type PersonState = "active" | "invited" | "expired" | "suspended";

export function personState(u: User): PersonState {
  if (u.suspended_at) return "suspended";
  if (u.invited) {
    return u.invite_expires_at && timeUntil(u.invite_expires_at) !== "expired" ? "invited" : "expired";
  }
  return "active";
}

export function name(u: User): string {
  return u.display_name || u.username;
}

// One line under a person's name
export function statusLine(u: User): string {
  switch (personState(u)) {
    case "suspended":
      return `suspended ${timeAgo(u.suspended_at)}${u.suspended_by ? ` by ${u.suspended_by}` : ""}`;
    case "invited":
      return `invited, link valid for ${timeUntil(u.invite_expires_at)}`;
    case "expired":
      return "invite expired";
  }
  return u.last_seen_at ? `last seen ${timeAgo(u.last_seen_at)}` : "never signed in";
}

export function inviteURL(token: string): string {
  return `${location.origin}${location.pathname}#/invite/${token}`;
}
