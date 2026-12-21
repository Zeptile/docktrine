import { writable } from "svelte/store";

// The sidebar folded to icons on wide screens, remembered in this browser
const STORAGE = "docktrine.sidebar.folded";

function stored(): boolean {
  try {
    return localStorage.getItem(STORAGE) === "1";
  } catch {
    return false;
  }
}

export const folded = writable<boolean>(stored());

folded.subscribe((f) => {
  try {
    if (f) localStorage.setItem(STORAGE, "1");
    else localStorage.removeItem(STORAGE);
  } catch {}
});
