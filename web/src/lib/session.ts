import { writable, derived, get } from "svelte/store";
import { api, auth, type Me, type Permission, type SecondStep, type User } from "./api";
import { can as canOn, canAnywhere, canGlobally, type Resource } from "./access";

// Who is signed in; null before loading and when signed out
export const me = writable<Me | null>(null);

// $can("apps.deploy", { app, env, server }) checks one resource;
// $can("apps.deploy") asks whether it is held anywhere
export const can = derived(me, ($me) => (p: Permission, r?: Resource) =>
  !!$me && (r ? canOn($me.access, p, r) : canAnywhere($me.access, p))
);

// $canEverywhere("users.manage"): held on every scope
export const canEverywhere = derived(me, ($me) => (p: Permission) => !!$me && canGlobally($me.access, p));

export async function loadMe(): Promise<Me | null> {
  try {
    const m = await api.me.get();
    me.set(m);
    return m;
  } catch {
    me.set(null);
    return null;
  }
}

// Whether signing in still needs a second factor: that answer has no user in it
export const needsMore = (r: User | SecondStep): r is SecondStep => !("id" in r);

export async function signOut() {
  if (get(me)?.via === "session") {
    await api.auth.logout().catch(() => {});
  }
  auth.clearKey();
  me.set(null);
}

export function displayName(m: Me | null): string {
  if (!m) return "";
  if (m.user) return m.user.display_name || m.user.username;
  return m.key_name ?? "API key";
}
