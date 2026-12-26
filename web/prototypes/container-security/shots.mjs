// The pictures in docs/plans/container-security.md. Needs ImageMagick.
import { execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { browser, open } from "./browser.mjs";

const out = fileURLToPath(new URL("../../../docs/plans/designs/", import.meta.url));
mkdirSync(out, { recursive: true });
const tmp = mkdtempSync(path.join(tmpdir(), "shots-"));

// Name, address, and the theme where it isn't light
const WIDE = [
  ["overview", "security"], ["overview-dark", "security", "dark"], ["nodes", "security/nodes"], ["apps", "security/apps"],
  ["node", "security/nodes/tor-1"], ["node-serious", "security/nodes/tor-2"], ["node-dark", "security/nodes/tor-1", "dark"], ["node-away", "security/nodes/mtl-1"], ["gateway", "security/gateway"],
  ["ports", "security/nodes/tor-1/ports", "light", "See who connects"], ["minimum", "security/nodes/tor-2/minimum"], ["container", "security/nodes/tor-1/container-portainer_agent"],
  ["profile", "apps/notes/production/security"], ["profile-stack", "apps/shop/production/security"], ["try", "apps/notes/production/security/try", "light", "Check first"],
  ["trying", "apps/forum/production/security"], ["put-back", "apps/photos/production/security"], ["configure", "apps/blog/production/configure"],
  ["looser", "apps/billing/production/security"], ["quarantine", "apps/billing/production/security/quarantine"], ["quarantined", "apps/wiki/production/security"], ["quarantined-dark", "apps/wiki/production/security", "dark"],
  ["lift", "apps/wiki/production/security/lift"], ["elsewhere", "elsewhere"],
];
// Side by side in one picture
const PHONES = [
  ["phone", [["security", "light"], ["security/nodes", "light"], ["security/nodes/tor-1", "dark"], ["apps/wiki/production/security", "dark"]]],
  ["phone-drawers", [["security/nodes/tor-1/minimum", "light"], ["apps/notes/production/security/try", "light"], ["apps/billing/production/security/quarantine", "dark"], ["apps/wiki/production/security/lift", "dark"]]],
];

const webp = (from, name) => execFileSync("magick", [...from, "-quality", "82", "-define", "webp:method=6", path.join(out, `${name}.webp`)]);

async function wide([name, to, theme = "light", press]) {
  const s = await open(1440, theme);
  await s.go(`#/${to}`);
  if (press) {
    await s.page.locator("dialog[open]").getByRole("button", { name: press }).click();
    await s.page.waitForTimeout(900);
  }
  // As tall as the page, so that the sidebar is too; a drawer keeps the window
  if (!(await s.page.locator("dialog[open]").count())) {
    const height = await s.page.evaluate(() => Math.max(820, document.querySelector("main").scrollHeight));
    await s.page.setViewportSize({ width: 1440, height });
    await s.page.waitForTimeout(100);
  }
  const file = path.join(tmp, `${name}.png`);
  await s.page.screenshot({ path: file });
  await s.close();
  webp([file], name);
}

async function phones([name, screens]) {
  const files = await Promise.all(screens.map(async ([to, theme], i) => {
    const s = await open(390, theme, 844);
    await s.go(`#/${to}`);
    const file = path.join(tmp, `${name}-${i}.png`);
    await s.page.screenshot({ path: file });
    await s.close();
    return file;
  }));
  webp([...files, "-bordercolor", "#8a8072", "-border", "1", "-background", "none", "+smush", "14"], name);
}

const queue = [...WIDE.map((w) => () => wide(w)), ...PHONES.map((p) => () => phones(p))];
await Promise.all(Array.from({ length: 4 }, async () => { while (queue.length) await queue.shift()(); }));
await browser.close();
