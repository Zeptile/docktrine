// Every screen in light and dark at three widths: no errors, nothing wider
// than the window, nothing empty. Then the drawers, used as someone would.
// "node check.mjs screens" or "use" runs one half.
import assert from "node:assert/strict";
import { readFileSync } from "node:fs";
import { browser, open } from "./browser.mjs";

const only = process.argv[2];
const screens = [...readFileSync(new URL("./screens.ts", import.meta.url), "utf8").matchAll(/to: "(#[^"]+)"/g)].map((m) => m[1]);
let failed = 0;

async function everyScreen(width, theme) {
  const s = await open(width, theme);
  for (const to of screens) {
    await s.go(to);
    const found = await s.page.evaluate(() => {
      const d = document.querySelector("dialog[open]");
      const box = d ?? document.querySelector("main");
      const past = [...box.querySelectorAll("button, a, input, select, p, h1, h2, h3, td, dd")].filter((e) => {
        const r = e.getBoundingClientRect();
        return r.width && r.right > innerWidth + 1 && !e.closest("nav") && !e.closest(".truncate");
      });
      return { over: document.documentElement.scrollWidth - innerWidth, past: past.map((e) => e.textContent.trim().slice(0, 40)), text: box.innerText.trim().length };
    });
    const wrong = [found.over > 0 && `${found.over}px too wide`, found.past.length && `past the edge: ${found.past}`, found.text < 20 && "empty", ...s.errors.splice(0)].filter(Boolean);
    if (wrong.length) { failed++; console.log(`FAIL ${width} ${theme} ${to}: ${wrong.join("; ")}`); }
  }
  await s.close();
  console.log(`${screens.length} screens at ${width} ${theme}`);
}

async function use(name, width, run) {
  const s = await open(width, "light");
  try {
    await run(s.page, s.go);
    assert.deepEqual(s.errors, []);
    console.log(`ok   ${name}`);
  } catch (e) { failed++; console.log(`FAIL ${name}: ${e.message.split("\n").slice(0, 4).join(" ")}`); }
  await s.close();
}
const dialog = (p) => p.locator("dialog[open]");
const button = (p, name) => dialog(p).getByRole("button", { name, exact: true });

const uses = [
  ["what needs someone leads to where it's solved, and Back returns", 1440, async (p, go) => {
    await go("#/security");
    await p.locator('[data-item="tor-1 host-ports"]').getByRole("link", { name: "Close them" }).click();
    await dialog(p).getByRole("heading", { name: "The node's own ports" }).waitFor();
    await p.goBack();
    await p.getByRole("heading", { level: 1, name: "Security" }).waitFor();
  }],
  ["unknown is never shown as fine", 1440, async (p, go) => {
    await go("#/security/nodes/mtl-1");
    assert.equal(await p.locator("main .light-live").count(), 0);
    assert.equal(await p.getByText(/checks? (is|are) fine/).count(), 0);
    await go("#/security/nodes");
    const row = p.getByTestId("nodes").getByRole("row", { name: /mtl-1/ });
    assert.equal(await row.locator(".light-live").count(), 0);
    await go("#/apps/analytics/production/security");
    assert.equal(await p.getByTestId("nodes").locator(".light-live").count(), 0);
  }],
  ["fine checks are folded, and open", 1440, async (p, go) => {
    await go("#/security/nodes/tor-2");
    const fine = p.getByText("Containers have Docker's seccomp filter");
    assert(!(await fine.isVisible()));
    await p.getByText(/checks are fine/).click();
    assert(await fine.isVisible());
  }],
  ["ports close only after the report", 1440, async (p, go) => {
    await go("#/security/nodes/tor-1");
    await p.getByTestId("settings").getByRole("link", { name: "Close them" }).click();
    assert.equal(await button(p, "Close the ports").count(), 0);
    await button(p, "See who connects").click();
    await dialog(p).getByTestId("node-ports-report").waitFor();
    await dialog(p).getByText("2 connections would be cut off").waitFor();
    await button(p, "Close the ports").click();
    await dialog(p).waitFor({ state: "detached" });
  }],
  ["a minimum says who is below it, and lowering warns", 1440, async (p, go) => {
    await go("#/security/nodes/tor-2/minimum");
    const set = dialog(p).getByRole("button", { name: /the minimum$/ });
    assert(await set.isDisabled());
    await dialog(p).getByRole("radio", { name: /^Strict/ }).click();
    await dialog(p).getByTestId("below").getByText("wiki/production").waitFor();
    await dialog(p).getByRole("radio", { name: /^None/ }).click();
    await dialog(p).getByText(/lets everyone who deploys to tor-2/).waitFor();
    await button(p, "Remove the minimum").click();
  }],
  ["accepting a container takes a reason", 1440, async (p, go) => {
    await go("#/security/nodes/tor-1");
    await p.getByTestId("containers").getByRole("row", { name: /portainer_agent/ }).getByRole("link").click();
    assert(await button(p, "Accept").isDisabled());
    await dialog(p).getByLabel("Why it's fine").fill("Until Portainer is gone");
    await button(p, "Accept").click();
    await p.getByText("portainer_agent is accepted").waitFor();
  }],
  ["a try is checked first, again after a change, and refused with why", 1440, async (p, go) => {
    await go("#/apps/notes/production/security");
    await p.getByRole("link", { name: "Try a stricter one" }).click();
    await button(p, "Check first").click();
    await button(p, "Try it for 3 minutes").waitFor();
    await dialog(p).getByLabel("Runs as").fill("1000");
    await button(p, "Check first").click();
    await p.waitForFunction(() => { const r = [...document.querySelectorAll("dialog[open] p")].find((e) => /couldn't write to its volume/.test(e.textContent))?.getBoundingClientRect(); return r && r.top > 0 && r.bottom < innerHeight; });
    await dialog(p).getByText(/couldn't write to its volume/).waitFor();
    assert(await button(p, "Try it for 3 minutes").isDisabled());
    await dialog(p).getByLabel("Try it anyway").check();
    await button(p, "Try it for 3 minutes").click();
    await p.getByTestId("progress").getByText("Watching strict").waitFor();
  }],
  ["a try offers only what the API takes", 1440, async (p, go) => {
    await go("#/apps/runner/production/security/try");
    assert.equal(await dialog(p).getByRole("radio").count(), 0);
    assert(await dialog(p).getByLabel(/Run it in gVisor/).isDisabled());
    assert(await button(p, "Check first").isDisabled());
    await dialog(p).getByLabel("Processes and threads").fill("4096");
    assert(await button(p, "Check first").isEnabled());
    await go("#/apps/notes/production/security/try");
    assert.equal(await dialog(p).getByRole("radio", { name: /Docker's own/ }).count(), 0);
  }],
  ["different findings of one check aren't put together", 1440, async (p, go) => {
    await go("#/security");
    await p.locator('[data-item="tor-1 minimum"]').getByText("The node has no minimum security profile").waitFor();
    await p.locator('[data-item="tor-2 minimum"]').getByText("Some apps run below").waitFor();
    await p.locator('[data-item="reboot"]').getByRole("link", { name: "tor-2" }).waitFor();
  }],
  ["trying again has what was missing filled in", 1440, async (p, go) => {
    await go("#/apps/photos/production/security");
    await p.getByRole("link", { name: "Add it and try again" }).click();
    assert.equal(await dialog(p).getByLabel("Directories it writes to").inputValue(), "/var/cache/nginx\n/run");
    assert.equal(await dialog(p).getByLabel("Runs as").inputValue(), "101");
  }],
  ["a service keeps settings of its own", 1440, async (p, go) => {
    await go("#/apps/shop/production/security/try");
    await dialog(p).getByLabel("Settings of").selectOption("db");
    assert.equal(await dialog(p).getByLabel("Runs as").inputValue(), "70");
    await dialog(p).getByLabel("Settings of").selectOption("web");
    assert(await dialog(p).getByRole("radio", { name: /The stack's/ }).isChecked());
    await dialog(p).getByLabel("Runs as").fill("101");
    await dialog(p).getByLabel("Settings of").selectOption("");
    assert.equal(await dialog(p).getByLabel("Runs as").inputValue(), "");
    await dialog(p).getByLabel("Settings of").selectOption("web");
    assert.equal(await dialog(p).getByLabel("Runs as").inputValue(), "101");
  }],
  ["configure takes a looser profile, and says what that needs", 1440, async (p, go) => {
    await go("#/apps/notes/production/configure");
    await p.getByText("Runs within hel-1's security minimum").waitFor();
    await p.getByRole("radio", { name: /Docker's own/ }).click();
    await p.getByText("Below hel-1's security minimum").waitFor();
  }],
  ["an app is put in quarantine from any tab", 1440, async (p, go) => {
    await go("#/apps/billing/production");
    await p.getByRole("link", { name: "Quarantine production" }).click();
    await button(p, "Put in quarantine").click();
    await p.getByText("billing/production is in quarantine").waitFor();
    await dialog(p).waitFor({ state: "detached" });
  }],
  ["in quarantine nothing deploys, and lifting says what wasn't changed", 1440, async (p, go) => {
    await go("#/apps/wiki/production");
    await p.getByTestId("quarantined").waitFor();
    for (const name of ["Redeploy"]) assert(await p.getByRole("button", { name }).isDisabled(), name);
    await go("#/apps/wiki/production/security");
    await p.getByTestId("reads").getByRole("row", { name: /SMTP_PASSWORD/ }).getByText("Changed", { exact: true }).waitFor();
    await p.getByRole("link", { name: "Lift" }).click();
    await dialog(p).getByText("Not changed since: SESSION_SECRET and wiki-db").waitFor();
    await dialog(p).getByRole("radio", { name: /same containers/ }).click();
    await button(p, "Let them go on").click();
    await p.getByText("wiki/production goes on").waitFor();
  }],
  ["on a phone the open tab is in view", 390, async (p, go) => {
    for (const to of ["#/apps/shop/production/security", "#/security/apps"]) {
      await go(to);
      const b = await p.locator("main nav a[aria-current]").boundingBox();
      assert(b.x >= 0 && b.x + b.width <= 390, `${to} at ${b.x}`);
    }
  }],
  ["a viewer has no buttons that change something", 1440, async (p, go) => {
    for (const to of ["#/apps/wiki/production/security", "#/apps/photos/production/security", "#/security/nodes/tor-1"]) {
      await go(`${to}?view=viewer`);
      for (const name of [/^Lift$/, /^Quarantine /, /^Destroy/, /[Tt]ry/, /^Change$/, /^Close them$/, /^Redeploy$/]) for (const role of ["button", "link"]) assert.equal(await p.locator("main").getByRole(role, { name }).count(), 0, `${name} on ${to}`);
    }
  }],
];

await Promise.all([
  ...(only === "use" ? [] : [1440, 820, 390].flatMap((w) => ["light", "dark"].map((t) => everyScreen(w, t)))),
  ...(only === "screens" ? [] : uses.map((u) => use(...u))),
]);
await browser.close();
console.log(failed ? `${failed} failed` : "all passed");
process.exit(failed ? 1 : 0);
