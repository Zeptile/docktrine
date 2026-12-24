// The pictures in docs/roadmap/managed-databases.md. Needs ImageMagick.
import { execFileSync } from "node:child_process";
import { mkdtempSync, mkdirSync } from "node:fs";
import { tmpdir } from "node:os";
import path from "node:path";
import { fileURLToPath } from "node:url";
import { browser, open } from "./browser.mjs";

const out = fileURLToPath(new URL("../../../docs/assets/designs/databases/", import.meta.url));
mkdirSync(out, { recursive: true });
const tmp = mkdtempSync(path.join(tmpdir(), "shots-"));

// Name, address, and the theme where it isn't light
const WIDE = [
  ["list", ""], ["empty", "?view=empty"], ["create", "/new?view=failing"], ["creating", "/status-db"],
  ["overview", "/shop-db"], ["overview-dark", "/shop-db", "dark"], ["new", "/notes-db"], ["problems", "/billing-db"], ["link", "/shop-db/overview/link"],
  ["data", "/shop-db/data"], ["import", "/shop-db/data/import"], ["snapshots", "/billing-db/snapshots"], ["restore", "/shop-db/snapshots/restore-s3"], ["restored", "/wiki-db/snapshots"],
  ["replicas", "/shop-db/replicas"], ["promote", "/shop-db/replicas/promote-2"], ["promote-force", "/events-db/replicas/promote-2"], ["fencing", "/queue-db/replicas"],
  ["monitoring", "/shop-db/monitoring"], ["settings", "/billing-db/settings"], ["settings-edit", "/shop-db/settings/edit"], ["upgrading", "/shop-db?view=upgrading"],
  ["destroy", "/shop-db/settings/destroy"],
];
// Side by side in one picture
const PHONES = [
  ["phone", [["", "light"], ["/billing-db", "light"], ["/shop-db/snapshots", "dark"], ["/shop-db/monitoring", "dark"]]],
  ["phone-drawers", [["/new", "light"], ["/shop-db/snapshots/restore", "light"], ["/events-db/replicas/promote-2", "dark"], ["/shop-db?view=upgrading", "dark"]]],
];

const webp = (from, name) => execFileSync("magick", [...from, "-quality", "82", "-define", "webp:method=6", path.join(out, `${name}.webp`)]);

async function wide([name, to, theme = "light"]) {
  const s = await open(1440, theme);
  await s.go(`#/databases${to}`);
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
    await s.go(`#/databases${to}`);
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
