// WireGuard keys and configs, made in the browser: Docktrine gets the public
// key only (docs/roadmap/private-network.md#devices). The config file is the
// same as the CLI's (wgnet.DeviceConfig.File).
import type { DeviceConfig } from "./api";

export interface KeyPair {
  privateKey: string;
  publicKey: string;
}

const toBase64 = (b: Uint8Array) => btoa(String.fromCharCode(...b));
const fromBase64 = (s: string) => Uint8Array.from(atob(s.replace(/-/g, "+").replace(/_/g, "/")), (c) => c.charCodeAt(0));

// A new key pair, as `wg genkey | wg pubkey` makes it
export async function generateKeyPair(): Promise<KeyPair> {
  const priv = crypto.getRandomValues(new Uint8Array(32));
  clamp(priv);
  return { privateKey: toBase64(priv), publicKey: toBase64(await publicKey(priv)) };
}

// The public key of a private one (base64, as wg prints them)
export async function publicKeyOf(privateKey: string): Promise<string> {
  const priv = fromBase64(privateKey);
  if (priv.length !== 32) throw new Error("a WireGuard key is 32 bytes");
  return toBase64(await publicKey(priv));
}

function clamp(k: Uint8Array) {
  k[0] &= 248;
  k[31] &= 127;
  k[31] |= 64;
}

// The browser's X25519 when it has one (all current ones do), else ours
async function publicKey(priv: Uint8Array): Promise<Uint8Array> {
  try {
    return await webCryptoPublic(priv);
  } catch {
    return x25519Base(priv);
  }
}

// PKCS#8 wrapping of a raw X25519 private key (RFC 8410)
const PKCS8_PREFIX = [0x30, 0x2e, 0x02, 0x01, 0x00, 0x30, 0x05, 0x06, 0x03, 0x2b, 0x65, 0x6e, 0x04, 0x22, 0x04, 0x20];

export async function webCryptoPublic(priv: Uint8Array): Promise<Uint8Array> {
  const pkcs8 = new Uint8Array([...PKCS8_PREFIX, ...priv]);
  const key = await crypto.subtle.importKey("pkcs8", pkcs8, { name: "X25519" }, true, ["deriveBits"]);
  const jwk = await crypto.subtle.exportKey("jwk", key);
  if (!jwk.x) throw new Error("no public key");
  return fromBase64(jwk.x);
}

// X25519 with the base point (RFC 7748), for browsers without it in
// WebCrypto. Only used once, on a key that's new, so time doesn't leak much.
const P = (1n << 255n) - 19n;
const A24 = 121665n;
const mod = (a: bigint) => ((a % P) + P) % P;

function pow(b: bigint, e: bigint): bigint {
  let r = 1n;
  b = mod(b);
  while (e > 0n) {
    if (e & 1n) r = (r * b) % P;
    b = (b * b) % P;
    e >>= 1n;
  }
  return r;
}

export function x25519Base(priv: Uint8Array): Uint8Array {
  const k = Uint8Array.from(priv);
  clamp(k);
  let scalar = 0n;
  for (let i = 31; i >= 0; i--) scalar = (scalar << 8n) | BigInt(k[i]);
  const x1 = 9n;
  let [x2, z2, x3, z3] = [1n, 0n, x1, 1n];
  let swap = 0n;
  for (let t = 254n; t >= 0n; t--) {
    const bit = (scalar >> t) & 1n;
    if (swap ^ bit) [x2, x3, z2, z3] = [x3, x2, z3, z2];
    swap = bit;
    const a = x2 + z2, aa = mod(a * a), b = x2 - z2, bb = mod(b * b), e = aa - bb;
    const c = x3 + z3, d = x3 - z3, da = mod(d * a), cb = mod(c * b);
    x3 = mod((da + cb) ** 2n);
    z3 = mod(x1 * mod((da - cb) ** 2n));
    x2 = mod(aa * bb);
    z2 = mod(e * (aa + A24 * e));
  }
  if (swap) [x2, z2] = [x3, z3];
  let u = mod(x2 * pow(z2, P - 2n));
  const out = new Uint8Array(32);
  for (let i = 0; i < 32; i++, u >>= 8n) out[i] = Number(u & 0xffn);
  return out;
}

// The config as the WireGuard apps and wg-quick read it. dns: false leaves
// the network's DNS out, like `devices add --no-dns`.
export function configFile(c: DeviceConfig, privateKey: string, dns = true): string {
  const lines = ["[Interface]", `PrivateKey = ${privateKey}`, `Address = ${c.address}`];
  if (c.mtu) lines.push(`MTU = ${c.mtu}`);
  if (dns && c.dns?.length) lines.push(`DNS = ${c.dns.join(", ")}`);
  lines.push("", "[Peer]", `PublicKey = ${c.gateway_public_key}`, `Endpoint = ${c.endpoint}`, `AllowedIPs = ${c.allowed_ips.join(", ")}`);
  if (c.persistent_keepalive) lines.push(`PersistentKeepalive = ${c.persistent_keepalive}`);
  return lines.join("\n") + "\n";
}

// What the API and wg-quick accept as a device's name
export function deviceNameError(name: string): string | null {
  if (!name) return "Give it a name";
  if (name.length > 15) return "15 characters at most";
  if (!/^[a-z][a-z0-9-]*$/.test(name)) return "Lowercase letters, digits and dashes, starting with a letter";
  return null;
}
