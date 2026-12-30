// The firewall's suggestions on the mock (firewall.ts). Every screen in light and dark at 1440, 820 and 390
// pixels, for errors and for what's wider than the window; then used as
// someone would. "node check-firewall.mjs 390" runs the screens at one width, "use" the
// rest. SHOTS=<directory> keeps a picture of each screen.
import assert from "node:assert/strict";
import { mkdirSync } from "node:fs";
import { browser, open } from "./browser.mjs";

const shots = process.env.SHOTS;
if (shots) mkdirSync(shots, { recursive: true });
const all = "#/firewall/suggestions";
const env = (app) => `#/apps/${app}/production/firewall`;
const item = (route, rule, path) => `?item=${encodeURIComponent(`${route}:${rule}:${path}`)}`;
const PATCH = item(3, 911100, "/api/bookings/");
const LONG = "/api/v2/organisations/reservations-and-appointments/recurring-bookings";

// By view (firewall.ts): a name for the picture, the address, and the buttons to
// press there
const screens = {
  "": { firewall: all, "one-route": `${all}?route=5`, likely: all + PATCH, unclear: all + item(3, 942100, "/search"), custom: all + item(5, 911100, "/api/posts/"), "put-away": [all + PATCH, "Not ours…"], allow: [all + item(5, 911100, "/api/posts/"), "Allow this rule…", "Check"], gone: all + item(3, 1, "/x"), overview: "#/firewall", events: "#/firewall/events", env: env("shop"), "env-likely": env("shop") + PATCH, "env-nothing": env("blog"), "env-off": env("notes"), "env-other-tab": "#/apps/shop/production/security", route: "#/routes/5" },
  empty: { firewall: all, env: env("shop") }, quiet: { firewall: all, env: env("shop") }, off: { firewall: all },
  old: { firewall: all, open: all + PATCH, env: env("shop") },
  error: { firewall: all, env: env("shop") }, slow: { firewall: all },
  long: { firewall: all, open: all + item(3, 943110, LONG), env: env("shop") },
  launched: { firewall: all + PATCH, env: env("shop") },
  viewer: { firewall: all, open: all + item(5, 911100, "/api/posts/"), env: env("shop") },
};
let failed = 0;

async function everyScreen(width, theme, view) {
  const s = await open(width, theme, view && `firewall-${view}`, 900, 1, view === "slow");
  for (const [name, at] of Object.entries(screens[view])) {
    const [to, ...press] = [at].flat();
    await s.go(to);
    for (const b of press) await button(s.page, b).click();
    if (view !== "slow") await s.page.waitForTimeout(150);
    const found = await s.page.evaluate(() => {
      const box = document.querySelector("dialog[open]") ?? document.querySelector("main");
      const past = [...box.querySelectorAll("button, a, input, p, h1, h2, h3, td, dd")].filter((e) => {
        const r = e.getBoundingClientRect();
        return r.width && r.right > innerWidth + 1 && !e.closest("nav, .truncate, .overflow-x-auto");
      });
      return { over: document.documentElement.scrollWidth - innerWidth, past: past.map((e) => e.textContent.trim().slice(0, 40)), text: box.innerText.trim() };
    });
    if (shots) await s.page.screenshot({ path: `${shots}/${view || "all"}-${name}-${width}-${theme}.png`, fullPage: !(await s.page.locator("dialog[open]").count()) });
    const wrong = [found.over > 0 && `${found.over}px too wide`, found.past.length && `past the edge: ${found.past}`, found.text.length < 20 && "empty", /undefined|NaN|\[object/.test(found.text) && "a value is missing", ...s.errors.splice(0)].filter(Boolean);
    if (wrong.length) { failed++; console.log(`FAIL ${width} ${theme} ${view} ${name}: ${wrong.join("; ")}`); }
  }
  await s.close();
}

async function use(name, width, view, run) {
  const s = await open(width, "light", view && `firewall-${view}`);
  try {
    await run(s.page, s.go);
    assert.deepEqual(s.errors, []);
    console.log(`ok   ${name}`);
  } catch (e) { failed++; console.log(`FAIL ${name}: ${e.message.split("\n").slice(0, 4).join(" ")}`); }
  await s.close();
}
const dialog = (p) => p.locator("dialog[open]");
const button = (p, name) => dialog(p).getByRole("button", { name, exact: true });
const row = (p, text) => p.getByTestId("suggestion").filter({ hasText: text });
const tab = (p, name) => p.locator("main nav").getByRole("link", { name });

const uses = [
  ["the tab counts the likely ones, and a row opens with its reasons and lines", 1440, "", async (p, go) => {
    await go("#/firewall");
    await tab(p, "Suggestions 3").click();
    await row(p, "943110").click();
    await dialog(p).getByText("The rule looks at the request's form, not at what's in it").waitFor();
    assert.match(await dialog(p).locator("pre").innerText(), /exclusions:\n +# Possible Session Fixation.*\n +- \{ rule: 943110, path: \/api\/bookings \}/);
    await p.context().grantPermissions(["clipboard-read", "clipboard-write"]);
    await button(p, "Copy the lines").click();
    assert.match(await p.evaluate(() => navigator.clipboard.readText()), /^http:\n {2}firewall:/);
    await p.keyboard.press("Escape");
    await dialog(p).waitFor({ state: "detached" });
    assert.equal(new URL(p.url()).hash, "#/firewall/suggestions");
  }],
  ["an unclear one offers no exclusion", 1440, "", async (p, go) => {
    await go("#/firewall/suggestions");
    await row(p, "942100").click();
    await dialog(p).getByText("2 customers had a session, of the 3 it takes").waitFor();
    assert.equal(await dialog(p).locator("pre").count(), 0);
    assert.equal(await button(p, "Copy the lines").count(), 0);
  }],
  ["on a custom route the form is filled in, checks, then applies", 390, "", async (p, go) => {
    await go("#/firewall/suggestions?route=5");
    assert.equal(await p.getByTestId("suggestion").count(), 2);
    await row(p, "911100").click();
    await button(p, "Allow this rule…").click();
    assert.equal(await dialog(p).getByRole("textbox", { name: "Path prefix" }).inputValue(), "/api/posts/");
    await button(p, "Check").click();
    await button(p, "Apply").click();
    await dialog(p).waitFor({ state: "detached" });
    await row(p, "911100").waitFor({ state: "detached" });
    assert.match(p.url(), /suggestions\?route=5$/);
  }],
  ["not ours takes a reason, can be left, and can be undone", 390, "", async (p, go) => {
    await go("#/apps/shop/production/firewall");
    await row(p, "911100").click();
    await button(p, "Not ours…").click();
    assert(await button(p, "Put away").isDisabled());
    await button(p, "Back").click();
    await button(p, "Not ours…").click();
    await dialog(p).getByLabel("Why it isn't the app's").fill("A scanner");
    await button(p, "Put away").click();
    await row(p, "911100").waitFor({ state: "detached" });
    await p.getByTestId("put-away").getByText("A scanner", { exact: true }).waitFor();
    assert.doesNotMatch(await p.locator("main pre").first().innerText(), /911100/);
    await p.getByRole("button", { name: "Suggest rule 911100 again" }).first().click();
    await row(p, "911100").waitFor();
  }],
  ["an environment says how many, and has the lines of all of them", 1440, "", async (p, go) => {
    await go("#/apps/shop/production");
    await p.getByTestId("env-suggestions").click();
    await p.getByText("Once you've looked at each, add under production in docktrine.yaml").waitFor();
    assert.equal((await p.locator("main pre").first().innerText()).match(/rule:/g).length, 2);
  }],
  ["an app launched here is told it needs a docktrine.yaml, on both pages", 1440, "launched", async (p, go) => {
    await go("#/firewall/suggestions");
    await row(p, "943110").click();
    await dialog(p).getByText("The app was launched here and has no docktrine.yaml yet").waitFor();
    await go("#/apps/shop/production/firewall");
    await p.getByText("The app was launched here and has none yet").waitFor();
  }],
  ["an older gateway: nothing is likely, and unknown isn't zero", 1440, "old", async (p, go) => {
    await go("#/firewall/suggestions");
    await p.getByText("100 requests can't be judged.").waitFor();
    assert.equal(await p.getByTestId("suggestions-likely").count(), 0);
    assert.equal(await row(p, "used the app before").count(), 0);
    await row(p, "943110").click();
    await dialog(p).getByText("Not known if they use the app").waitFor();
  }],
  ["one route that can't be judged doesn't hide the others", 1440, "error", async (p, go) => {
    await go("#/firewall/suggestions");
    await p.getByText("Couldn't look at shop/production: database is locked").waitFor();
    assert.equal(await p.getByTestId("suggestion").count(), 2);
    await go("#/apps/shop/production/firewall");
    await p.getByText("Couldn't look at shop/production").waitFor();
    assert.equal(await p.getByText("Nothing to suggest").count(), 0);
  }],
  ["who may only look has no buttons that change anything", 1440, "viewer", async (p, go) => {
    await go("#/firewall/suggestions");
    assert.equal(await p.getByRole("button", { name: /^Suggest rule/ }).count(), 0);
    await row(p, "/api/posts/").click();
    await dialog(p).getByText("routes.manage").waitFor();
    assert.equal(await button(p, "Not ours…").count() + await button(p, "Allow this rule…").count(), 0);
  }],
];

const only = process.argv[2];
const widths = [1440, 820, 390].filter((w) => !only || only === String(w));
const jobs = [
  ...widths.flatMap((w) => ["light", "dark"].flatMap((t) => Object.keys(screens).map((v) => () => everyScreen(w, t, v)))),
  ...(only && only !== "use" ? [] : uses).map((u) => () => use(...u)),
];
const n = Object.values(screens).reduce((a, s) => a + Object.keys(s).length, 0) * 2 * widths.length;
await Promise.all(Array.from({ length: 4 }, async () => { for (let j = jobs.shift(); j; j = jobs.shift()) await j(); }));
await browser.close();
console.log(`${n} screens${only && only !== "use" ? "" : `, ${uses.length} uses`}: ${failed ? `${failed} failed` : "all passed"}`);
process.exit(failed ? 1 : 0);
