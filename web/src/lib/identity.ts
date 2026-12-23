import { get, writable } from "svelte/store";

// The API asks people to prove that it's them before a sensitive action,
// when they didn't sign in or confirm lately. Every request that's answered
// so opens the one dialog (ConfirmIdentity) and goes again after it.
export interface IdentityRequest {
  // What the API says it's for
  reason: string;
  done: (ok: boolean) => void;
}

export const identityRequest = writable<IdentityRequest | null>(null);

let asking: Promise<boolean> | null = null;

// Resolves to whether they did. Requests refused at the same time share the
// answer.
export function confirmIdentity(reason: string): Promise<boolean> {
  asking ??= new Promise<boolean>((resolve) => {
    identityRequest.set({
      reason,
      done: (ok) => {
        asking = null;
        identityRequest.set(null);
        resolve(ok);
      },
    });
  });
  return asking;
}

export const cancelIdentity = () => get(identityRequest)?.done(false);
