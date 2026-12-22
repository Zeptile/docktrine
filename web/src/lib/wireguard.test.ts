import { test } from "node:test";
import assert from "node:assert/strict";
import { configFile, deviceNameError, generateKeyPair, publicKeyOf, webCryptoPublic, x25519Base } from "./wireguard.ts";
import { qrPath } from "./qr.ts";

const hex = (s: string) => Uint8Array.from(s.match(/../g)!, (h) => parseInt(h, 16));
const toHex = (b: Uint8Array) => [...b].map((x) => x.toString(16).padStart(2, "0")).join("");

// RFC 7748, section 6.1: Alice's keys
const alicePriv = "77076d0a7318a57d3c16c17251b26645df4c2f87ebc0992ab177fba51db92c2a";
const alicePub = "8520f0098930a754748b7ddcb43ef75a0dbf3a0d26381af4eba4a98eaa9b4e6a";

test("X25519 of the base point matches RFC 7748, ours and WebCrypto's", async () => {
  assert.equal(toHex(x25519Base(hex(alicePriv))), alicePub);
  // WebCrypto gets the key clamped, as we keep them
  const k = hex(alicePriv);
  k[0] &= 248; k[31] &= 127; k[31] |= 64;
  assert.equal(toHex(await webCryptoPublic(k)), alicePub);
});

test("makes clamped key pairs whose public key is the private one's", async () => {
  for (let i = 0; i < 5; i++) {
    const { privateKey, publicKey } = await generateKeyPair();
    const priv = Uint8Array.from(atob(privateKey), (c) => c.charCodeAt(0));
    assert.equal(priv.length, 32);
    assert.equal(priv[0] & 7, 0);
    assert.equal(priv[31] & 0xc0, 0x40);
    assert.equal(await publicKeyOf(privateKey), publicKey);
    assert.equal(btoa(String.fromCharCode(...x25519Base(priv))), publicKey);
  }
});

const config = {
  address: "10.88.255.254/32", mtu: 1420, gateway_public_key: "GW=", endpoint: "wg.example.com:51820",
  allowed_ips: ["10.88.0.0/16"], persistent_keepalive: 25, dns: ["10.88.0.1"],
};

// The same file as wgnet's TestDeviceConfigFile
test("writes the config as the CLI does, with or without DNS", () => {
  const want = `[Interface]
PrivateKey = PRIV=
Address = 10.88.255.254/32
MTU = 1420
DNS = 10.88.0.1

[Peer]
PublicKey = GW=
Endpoint = wg.example.com:51820
AllowedIPs = 10.88.0.0/16
PersistentKeepalive = 25
`;
  assert.equal(configFile(config, "PRIV="), want);
  assert.equal(configFile(config, "PRIV=", false), want.replace("DNS = 10.88.0.1\n", ""));
  assert.equal(configFile({ ...config, dns: undefined }, "PRIV="), want.replace("DNS = 10.88.0.1\n", ""));
});

test("checks names as the API does", () => {
  assert.equal(deviceNameError("phone"), null);
  assert.equal(deviceNameError("ana-laptop2"), null);
  assert.ok(deviceNameError(""));
  assert.ok(deviceNameError("2phone"));
  assert.ok(deviceNameError("-phone"));
  assert.ok(deviceNameError("Phone"));
  assert.ok(deviceNameError("a-very-long-name"));
});

test("draws a QR code with its quiet zone", () => {
  const { size, path } = qrPath(configFile(config, "PRIV="));
  assert.ok(size >= 41, `size ${size}`);
  assert.match(path, /^M4 4h1v1h-1z/);
});
