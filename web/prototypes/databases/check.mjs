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
  ["a row opens its database, and Back returns", 1440, async (p, go) => {
    await go("#/databases");
    await p.getByTestId("databases").getByRole("row", { name: /shop-db/ }).click();
    await p.getByRole("heading", { level: 1, name: "shop-db" }).waitFor();
    await p.goBack();
    await p.getByRole("heading", { level: 1, name: "Databases" }).waitFor();
  }],
  ["creating asks for a good name and room", 1440, async (p, go) => {
    await go("#/databases/new");
    const create = p.getByRole("button", { name: /^Create/ });
    assert(await create.isDisabled());
    for (const [name, hint] of [["Shop", /Lowercase/], ["x-ro", /-ro/], ["shop-db", /already/]]) {
      await p.getByLabel("Name").fill(name);
      await p.getByText(hint).first().waitFor();
      assert(await create.isDisabled(), name);
    }
    await p.getByLabel("Name").fill("forum-db");
    assert(await create.isEnabled());
    await p.getByRole("radio", { name: "8 GB" }).click();
    await p.getByText(/Not enough memory/).waitFor();
    assert(await create.isDisabled());
    await p.getByRole("radio", { name: "4 GB" }).click();
    await create.click();
    await p.getByText("Creating status-db").waitFor();
  }],
  ["restoring refuses times nothing has", 1440, async (p, go) => {
    await go("#/databases/billing-db/snapshots");
    await p.getByRole("link", { name: "Restore", exact: true }).first().click();
    const when = dialog(p).getByLabel("Moment, in your time");
    const act = dialog(p).getByRole("button", { name: /^Restore into/ });
    assert(await act.isEnabled());
    for (const [t, says] of [["2026-12-11T10:00:00", /nearest that work/i], ["2026-10-01T10:00:00", /Too long ago/], ["2027-01-01T00:00:00", /hasn't come/]]) {
      await when.fill(t);
      await dialog(p).getByText(says).waitFor();
      assert(await act.isDisabled(), t);
    }
    await when.fill("2026-12-14T10:00:00");
    await dialog(p).getByText("in S3", { exact: false }).first().waitFor();
    await dialog(p).getByRole("radio", { name: /billing-db itself/ }).click();
    await button(p, "Replace the data of billing-db").click();
    await p.getByText("Restoring billing-db").waitFor();
    // The drawer closes with the address, a moment later
    await dialog(p).waitFor({ state: "detached" });
  }],
  ["a snapshot's row restores to its time", 1440, async (p, go) => {
    await go("#/databases/shop-db/snapshots");
    await p.getByTestId("snapshots").getByRole("row", { name: /20 Dec/ }).getByRole("link", { name: "Restore" }).click();
    assert.equal((await dialog(p).getByLabel("Moment, in your time").inputValue()).slice(0, 16), "2026-12-20T03:00");
    await p.keyboard.press("Escape");
    await p.waitForFunction(() => location.hash === "#/databases/shop-db/snapshots");
  }],
  ["promoting by force needs the name", 1440, async (p, go) => {
    await go("#/databases/events-db");
    await p.getByRole("link", { name: "Promote mtl-1" }).click();
    const act = button(p, "Promote mtl-1 by force");
    assert(await act.isDisabled());
    await dialog(p).getByLabel(/Type/).fill("events-d");
    assert(await act.isDisabled());
    await dialog(p).getByLabel(/Type/).fill("events-db");
    await act.click();
    await p.getByText("Promoting mtl-1").waitFor();
  }],
  ["destroying keeps the data unless its name is typed", 1440, async (p, go) => {
    await go("#/databases/shop-db/settings");
    await p.getByRole("link", { name: "Destroy" }).click();
    assert(await button(p, "Destroy, keep the data").isEnabled());
    await dialog(p).getByRole("radio", { name: /Delete it/ }).click();
    assert(await button(p, "Delete everything").isDisabled());
    await dialog(p).getByLabel(/Type/).fill("shop-db");
    assert(await button(p, "Delete everything").isEnabled());
  }],
  ["settings say what restarts, and refuse Docktrine's own", 1440, async (p, go) => {
    await go("#/databases/shop-db/settings/edit");
    assert(await button(p, "Apply").isDisabled());
    await dialog(p).getByLabel("Value of work_mem").fill("32MB");
    await dialog(p).getByText("Applied without a restart").waitFor();
    await dialog(p).getByLabel("Value of max_connections").fill("300");
    await button(p, "Apply and restart").waitFor();
    await dialog(p).getByLabel("Setting", { exact: true }).last().fill("archive_mode");
    await dialog(p).getByText("archive_mode is Docktrine's own").waitFor();
    assert(await button(p, "Apply and restart").isDisabled());
  }],
  ["unlinking asks first, over the drawer", 1440, async (p, go) => {
    await go("#/databases/shop-db/overview/link-0");
    await dialog(p).getByRole("button", { name: "Unlink" }).click();
    await p.getByText("Unlink shop/production?").waitFor();
    await p.getByRole("button", { name: "Cancel" }).last().click();
    await dialog(p).getByRole("heading", { name: "shop/production" }).waitFor();
  }],
  ["a waiting link's buttons aren't under its row's link", 1440, async (p, go) => {
    await go("#/databases/shop-db");
    await p.getByRole("button", { name: "Approve" }).click();
    await p.getByText("shop/preview is linked").waitFor();
    assert.equal(await dialog(p).count(), 0);
  }],
  ["on a phone the open tab is in view", 390, async (p, go) => {
    for (const t of ["console", "monitoring", "overview"]) {
      await go(`#/databases/shop-db/${t}`);
      const b = await p.locator("main nav a[aria-current]").boundingBox();
      assert(b.x >= 0 && b.x + b.width <= 390, `${t} at ${b.x}`);
    }
  }],
  ["a viewer has no buttons that change something", 1440, async (p, go) => {
    await go("#/databases/shop-db?view=viewer");
    for (const name of ["Take a snapshot", "Approve"]) assert.equal(await p.getByRole("button", { name }).count(), 0, name);
    for (const name of ["Link an app", "Console"]) assert.equal(await p.getByRole("link", { name }).count(), 0, name);
  }],
];

await Promise.all([
  ...(only === "use" ? [] : [1440, 820, 390].flatMap((w) => ["light", "dark"].map((t) => everyScreen(w, t)))),
  ...(only === "screens" ? [] : uses.map((u) => use(...u))),
]);
await browser.close();
console.log(failed ? `${failed} failed` : "all passed");
process.exit(failed ? 1 : 0);
