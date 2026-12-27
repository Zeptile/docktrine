// The user docs' pictures of the security pages and the firewall's
// suggestions, in light and dark, at the size
// of the other ones there. "node shots.mjs security" takes only that one.
import { browser, open } from "./browser.mjs";

const dir = new URL("../../../docs/assets/screenshots/", import.meta.url).pathname;
const dialog = (p) => p.locator("dialog[open]");
// Name, what the session sees (mock.ts), where, and what to do there first
const shots = [
  ["security", "", "#/security"],
  ["security-node", "", "#/security/nodes/tor-1"],
  ["quarantine", "", "#/apps/wiki/production/security", (p) => p.getByTestId("quarantined").evaluate((e) => scrollBy(0, e.getBoundingClientRect().top - 32))],
  ["security-try", "", "#/apps/notes/production/security/try", async (p) => {
    await dialog(p).getByRole("button", { name: "Check first" }).click();
    await dialog(p).getByTestId("found").waitFor();
  }],
  ["node-ports", "", "#/security/nodes/tor-1/ports", async (p) => {
    await dialog(p).getByRole("button", { name: "See who connects" }).click();
    await dialog(p).getByTestId("node-ports-report").waitFor();
  }],
  ["firewall-suggestions", "", "#/firewall/suggestions"],
  ["firewall-suggestion", "", "#/firewall/suggestions?item=3:943110:/api/bookings", (p) => dialog(p).waitFor()],
  ["network-node", "up", "#/network/nodes/mtl-1", async (p) => {
    await dialog(p).getByTestId("sample").click();
    await dialog(p).getByTestId("isolation-report").waitFor();
  }],
];

const wanted = process.argv.slice(2);
await Promise.all(shots.filter(([name]) => !wanted.length || wanted.includes(name)).flatMap(([name, view, to, before]) => ["light", "dark"].map(async (theme) => {
  const s = await open(1440, theme, view, 967, 2560 / 1440);
  await s.go(to);
  await before?.(s.page);
  // Without the ring around what has the focus
  await s.page.evaluate(() => document.activeElement?.blur());
  await s.page.waitForTimeout(300);
  await s.page.screenshot({ path: `${dir}${name}-${theme}.png` });
  if (s.errors.length) throw new Error(`${name}: ${s.errors}`);
  await s.close();
})));
await browser.close();
