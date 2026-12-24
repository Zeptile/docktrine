// Viewing Docktrine as someone else: an admin sees what a person, a team's
// member, a role or an API key sees, read-only. The server does it for each
// request with this header; this tab remembers who, across reloads. Other
// tabs stay the admin's own.
export type ViewKind = "user" | "team" | "role" | "key";

export interface ViewingAs {
  kind: ViewKind;
  id: number;
  name: string;
  // The admin
  by: string;
}

export const VIEW_AS_HEADER = "X-Docktrine-View-As";
const KEY = "docktrine.viewAs";

interface Stored {
  as: string;
  // The page it was started from
  back: string;
}

// "user:3", or null when looking as oneself. Pure, for the tests
export function parseViewAs(stored: string | null): Stored | null {
  try {
    const v = JSON.parse(stored ?? "null");
    if (v && /^(user|team|role|key):\d+$/.test(v.as)) return { as: v.as, back: typeof v.back === "string" && v.back.startsWith("#/") ? v.back : "#/" };
  } catch {
    // Not ours
  }
  return null;
}

const read = () => (typeof sessionStorage === "undefined" ? null : parseViewAs(sessionStorage.getItem(KEY)));

export const viewAsTarget = (): string | null => read()?.as ?? null;

export const forgetViewAs = () => sessionStorage.removeItem(KEY);

// Both reload the page: nothing the other could see may stay on screen
export function startViewAs(kind: ViewKind, id: number) {
  sessionStorage.setItem(KEY, JSON.stringify({ as: `${kind}:${id}`, back: location.hash || "#/" }));
  location.hash = "#/";
  location.reload();
}

export function stopViewAs() {
  const back = read()?.back ?? "#/";
  forgetViewAs();
  location.hash = back;
  location.reload();
}

// Who that is, after "Viewing as"
export function viewingLabel(v: ViewingAs): { who: string; note: string } {
  switch (v.kind) {
    case "team":
      return { who: `a member of ${v.name}`, note: "with only what the team gives" };
    case "role":
      return { who: `the role ${v.name}`, note: "granted everywhere" };
    case "key":
      return { who: `the API key ${v.name}`, note: "" };
  }
  return { who: v.name, note: "" };
}
