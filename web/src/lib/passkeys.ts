// Passkeys in the browser: the API's options and answers are JSON, and
// navigator.credentials wants bytes. PublicKeyCredential's own JSON methods
// are missing in older browsers and from some password managers.

// What /auth/passkey/options and /me/passkeys answer; the browser checks
// the rest of it
export interface PasskeyOptions {
  publicKey: Record<string, any>;
}
export type PasskeyCredential = Record<string, unknown>;

export function toBytes(text: string): Uint8Array<ArrayBuffer> {
  const binary = atob(text.replace(/-/g, "+").replace(/_/g, "/"));
  return Uint8Array.from(binary, (c) => c.charCodeAt(0));
}

export function fromBytes(bytes: ArrayBuffer): string {
  const binary = Array.from(new Uint8Array(bytes), (b) => String.fromCharCode(b)).join("");
  return btoa(binary).replace(/\+/g, "-").replace(/\//g, "_").replace(/=+$/, "");
}

// Passkeys are bound to a hostname and need HTTPS (or this machine)
export const isAddress = (hostname: string) => /^[\d.]+$/.test(hostname) || hostname.includes(":");
export const passkeysWork = () =>
  typeof window !== "undefined" && window.isSecureContext && !!window.PublicKeyCredential && !isAddress(location.hostname);

const descriptors = (list?: { id: string }[]) => (list ?? []).map((d) => ({ ...d, id: toBytes(d.id) }));

export async function createPasskey({ publicKey: o }: PasskeyOptions): Promise<PasskeyCredential> {
  const made = await prompt(() =>
    navigator.credentials.create({
      publicKey: {
        ...o,
        challenge: toBytes(o.challenge),
        user: { ...o.user, id: toBytes(o.user.id) },
        excludeCredentials: descriptors(o.excludeCredentials),
      } as unknown as PublicKeyCredentialCreationOptions,
    })
  );
  const response = made.response as AuthenticatorAttestationResponse;
  return {
    ...common(made),
    response: {
      clientDataJSON: fromBytes(response.clientDataJSON),
      attestationObject: fromBytes(response.attestationObject),
      transports: response.getTransports?.() ?? [],
    },
  };
}

export async function askPasskey({ publicKey: o }: PasskeyOptions): Promise<PasskeyCredential> {
  const used = await prompt(() =>
    navigator.credentials.get({
      publicKey: {
        ...o,
        challenge: toBytes(o.challenge),
        allowCredentials: descriptors(o.allowCredentials),
      } as unknown as PublicKeyCredentialRequestOptions,
    })
  );
  const response = used.response as AuthenticatorAssertionResponse;
  return {
    ...common(used),
    response: {
      clientDataJSON: fromBytes(response.clientDataJSON),
      authenticatorData: fromBytes(response.authenticatorData),
      signature: fromBytes(response.signature),
      ...(response.userHandle && { userHandle: fromBytes(response.userHandle) }),
    },
  };
}

const common = (c: PublicKeyCredential) => ({
  id: c.id,
  rawId: fromBytes(c.rawId),
  type: c.type,
  authenticatorAttachment: c.authenticatorAttachment ?? undefined,
  clientExtensionResults: {},
});

// The browser's prompt failed, or was closed: said for people
export class PasskeyError extends Error {}

async function prompt(ask: () => Promise<Credential | null>): Promise<PublicKeyCredential> {
  try {
    const c = await ask();
    if (c) return c as PublicKeyCredential;
  } catch (e) {
    throw new PasskeyError(explain(e instanceof Error ? e.name : ""));
  }
  throw new PasskeyError(explain(""));
}

export function explain(name: string): string {
  switch (name) {
    // Browsers don't say which of these it was
    case "NotAllowedError":
    case "AbortError":
      return "The passkey prompt was closed, timed out, or found no passkey.";
    case "InvalidStateError":
      return "This device already has a passkey for your account.";
    case "SecurityError":
      return "Passkeys need Docktrine opened at its own hostname over HTTPS.";
    case "NotSupportedError":
    case "ConstraintError":
      return "This device can't hold a passkey that checks a fingerprint, face or PIN.";
  }
  return "Your browser couldn't use a passkey.";
}

// A name to start from, which people can change
export function deviceName(userAgent: string): string {
  const devices: [RegExp, string][] = [
    [/iPhone/, "iPhone"],
    [/iPad/, "iPad"],
    [/Android/, "Android phone"],
    [/CrOS/, "Chromebook"],
    [/Mac OS X/, "Mac"],
    [/Windows/, "Windows PC"],
    [/Linux/, "Linux computer"],
  ];
  return devices.find(([re]) => re.test(userAgent))?.[1] ?? "Passkey";
}
