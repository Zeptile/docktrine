// The prototype in a browser: every screen of every install in light and dark
// at three widths (no errors, nothing wider than the window, nothing empty),
// then used as someone would. "screens" or "use", and a width, run a part, and
// parts can run side by side. SHOTS=<directory> keeps a picture of each screen.
//   PLAYWRIGHT  playwright-core's index.mjs, if it isn't installed here
//   CHROMIUM    the browser (/usr/bin/chromium)
//   AT          where it is: an address, or the built file (http://localhost:5181/)
import assert from "node:assert/strict";
import { mkdirSync } from "node:fs";
const { chromium } = await import(process.env.PLAYWRIGHT ?? "playwright-core");
const AT = process.env.AT ?? "http://localhost:5181/";
const browser = await chromium.launch({ executablePath: process.env.CHROMIUM ?? "/usr/bin/chromium" });
const only = process.argv.find((a) => a === "screens" || a === "use");
const width = Number(process.argv.at(-1)) || 0;
const widths = width ? [width] : [1440, 820, 390];
const shots = process.env.SHOTS;
if (shots) mkdirSync(shots, { recursive: true });

async function open(install, width, theme, hash = "#/storage", framed = true) {
  const context = await browser.newContext({ viewport: { width, height: 900 }, colorScheme: theme, reducedMotion: "reduce", locale: "en-GB" });
  const page = await context.newPage();
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  // The sidebar asks an API that isn't there
  page.on("console", (m) => m.type() === "error" && !/Failed to load resource|file:|CORS/.test(m.text()) && errors.push(m.text()));
  await page.goto(`${AT}?install=${install}${framed ? "&frame" : ""}${hash}`, { timeout: 60_000 });
  await page.locator("main").waitFor();
  const go = async (h) => { await page.evaluate((x) => (location.hash = x), h); await page.waitForTimeout(60); };
  return { page, go, errors, close: () => context.close() };
}

const tabs = ["", "/destinations", "/backups", "/docktrine", "/sqlite", "/cluster", "/buckets"].map((t) => `#/storage${t}`);
const many = (L = (x) => x) => [
  ...tabs,
  ...["new", L("offsite"), "cluster", "attic", "gateway", `edit-${L("offsite")}`, `remove-${L("offsite")}`, "use-backups", "use-images", "use-self"].map((x) => `#/storage/destinations/${x}`),
  ...["kit", "recover"].map((x) => `#/storage/docktrine/${x}`),
  ...["new", "add", "outside", "restore", "upgrade", ...["", "/drain", "/replace"].flatMap((x) => [`nodes/${L("tor-1")}${x}`, `nodes/hel-1${x}`])].map((x) => `#/storage/cluster/${x}`),
  ...["new", ...["", "/files/2027/01", `/files/2027/01/-/${L("first-snow.jpg")}`, "/access", "/access/link", "/access/key", "/settings", "/settings/public", "/settings/rules", "/settings/delete"].map((x) => L("photos") + x), "exports", "nothing"].map((x) => `#/storage/buckets/${x}`),
  ...["notes", "analytics", "photos", "shop", "billing"].flatMap((a) => ["backups", "backups/places", "sqlite", "sqlite/restore", "sqlite/move", "sqlite/lost"].map((x) => `#/apps/${L(a)}/production/${x}`)),
  "#/apps/blog/production/backups", "#/apps/wiki/production/backups", "#/apps",
];
const LONG = { offsite: "encrypted-offsite-backups-canada-east", photos: "customer-uploaded-original-photographs", "tor-1": "production-eu-central-1a.compute.internal.example.com", notes: "internal-knowledge-base-and-runbooks", billing: "customer-billing-and-invoicing-service", "first-snow.jpg": "a-very-long-file-name-that-somebodys-camera-and-phone-made-up-together-20270101-093000.jpg" };
const screens = {
  trouble: many(), long: many((x) => LONG[x] ?? x), fine: many(), viewer: [...tabs, "#/storage/buckets/photos", "#/storage/buckets/photos/settings", "#/apps/notes/production/sqlite", "#/apps/shop/production/backups", "#/storage/cluster/nodes/tor-1"],
  new: [...tabs, "#/storage/destinations/new", "#/storage/docktrine/setup", "#/storage/cluster/new", "#/storage/buckets/new", "#/apps/notes/production/sqlite", "#/apps/notes/production/backups"],
  one: [...tabs, "#/storage/docktrine/kit", "#/storage/buckets/new", "#/apps/notes/production/sqlite"],
  nodes: [...tabs, "#/storage/cluster/new", "#/storage/destinations/on-tor-1", "#/apps/notes/production/sqlite", "#/apps/notes/production/backups"],
  rebuilt: tabs, shut: [...tabs, "#/storage?take-over"], error: tabs, loading: tabs.slice(0, 1),
};
let failed = 0;

async function everyScreen(install, width, theme) {
  const s = await open(install, width, theme);
  for (const to of screens[install]) {
    await s.go(to);
    const found = await s.page.evaluate(() => {
      const box = document.querySelector("dialog[open]") ?? document.querySelector("main");
      const edge = box.getBoundingClientRect().right;
      const past = [...box.querySelectorAll("button, a, input, select, p, h1, h2, h3, td, dd, li")].filter((e) => {
        const r = e.getBoundingClientRect();
        return r.width && r.right > Math.min(innerWidth, edge) + 1 && !e.closest("nav, pre");
      });
      const thin = [...box.querySelectorAll('td[data-card="title"], h1, h2')].filter((e) => { const r = e.getBoundingClientRect(); return r.width && r.width < 70 && r.height > 90; }).length;
      return { thin, over: document.documentElement.scrollWidth - innerWidth, past: past.map((e) => e.textContent.trim().slice(0, 40)), text: box.innerText.trim().length, odd: box.innerText.match(/undefined|NaN|\[object|\s\.(\s|$)/)?.[0] };
    });
    if (shots) await s.page.screenshot({ path: `${shots}/${install}${to.replace(/[^a-z0-9]+/gi, "-")}-${width}-${theme}.png`, fullPage: !(await s.page.locator("dialog[open]").count()) });
    const wrong = [found.over > 0 && `${found.over}px too wide`, found.past.length && `past the edge: ${found.past}`, found.thin && "a name has no room", found.text < 20 && "empty", found.odd && `says ${found.odd}`, ...s.errors.splice(0)].filter(Boolean);
    if (wrong.length) { failed++; console.log(`FAIL ${width} ${theme} ${install} ${to}: ${wrong.join("; ")}`); }
  }
  await s.close();
}

async function use(name, install, run, width = 1440) {
  const s = await open(install, width, "light");
  const p = s.page, drawer = p.locator("dialog.drawer[open]");
  const t = { ...s, p, drawer, main: p.locator("main"), sees: (text, at = p.locator("main")) => at.getByText(text).first().waitFor({ timeout: 15_000 }), press: (label, at = p) => at.getByRole("button", { name: label, exact: true }).first().click(), follow: (label, at = p.locator("main")) => at.locator("a", { hasText: label }).first().click(), closed: () => drawer.waitFor({ state: "detached" }).catch(() => assert.fail("the drawer stays open")), toast: (text) => p.getByText(text).first().waitFor({ timeout: 15_000 }) };
  try { await run(t); assert.deepEqual(s.errors, []); console.log(`ok   ${name}`); }
  catch (e) { failed++; console.log(`FAIL ${name}: ${e.message.split("\n").slice(0, 4).join(" ")}`); if (shots) await p.screenshot({ path: `${shots}/FAIL-${name.replace(/\W+/g, "-")}.png` }); }
  await s.close();
}

if (only !== "use") for (const install of Object.keys(screens)) {
  await Promise.all(widths.flatMap((w) => ["light", "dark"].map((theme) => everyScreen(install, w, theme))));
  console.log(`${screens[install].length} screens of ${install}, ${widths.join("/")}, light and dark`);
}
if (only !== "screens") for (const width of widths.filter((w) => w !== 820)) {
  const u = (name, install, run) => use(`${name}, ${width}`, install, run, width);
  await u("from nothing to a safe copy", "new", async (t) => {
    await t.follow("Set it up");
    await t.sees("There is no place for it yet", t.drawer);
    await t.follow("Add one", t.drawer);
    await t.drawer.getByLabel("Name", { exact: true }).fill("offsite");
    await t.drawer.getByLabel("Address").fill("http://s3.example.com");
    assert(await t.drawer.getByRole("button", { name: "Test and save" }).isDisabled(), "plain HTTP is taken");
    await t.drawer.getByLabel("Address").fill("https://s3.example.com");
    await t.drawer.getByLabel("Bucket").fill("acme");
    await t.drawer.getByLabel("Access key").fill("wrong");
    await t.drawer.getByLabel("Secret key").fill("x");
    await t.press("Test and save", t.drawer);
    await t.sees("Nothing was saved", t.drawer);
    await t.drawer.getByLabel("Access key").fill("AK1");
    await t.press("Test and save", t.drawer);
    await t.drawer.getByText("You get the recovery kit").waitFor();
    await t.press("Go on", t.drawer);
    const words = await t.drawer.getByTestId("words").innerText();
    assert(await t.drawer.getByRole("button", { name: "Download" }).isDisabled(), "a kit without typing the words");
    await t.drawer.getByLabel("Type it").fill(words);
    await t.press("Download", t.drawer);
    await t.closed();
    await t.sees("Why it's safe");
    await t.go("#/storage");
    assert.equal(await t.p.getByTestId("readout-own").locator(".figure").innerText(), "Safe");
  });
  await u("an app's backups to another place", "trouble", async (t) => {
    await t.follow("Send it elsewhere");
    await t.drawer.getByText("offsite", { exact: true }).click();
    await t.press("Save", t.drawer);
    await t.sees("Still there if tor-1 is lost");
    await t.press("Back up now");
    await t.toast("wiki/production is backed up");
  });
  await u("a failed backup, and a copy that is only elsewhere", "trouble", async (t) => {
    await t.go("#/storage/backups");
    await t.p.getByRole("radio", { name: "At risk" }).click();
    await t.sees("billing/production");
    assert.equal(await t.main.getByText("shop/production").count(), 0);
    await t.follow("billing/production");
    await t.sees("The connection broke");
    await t.go("#/storage/backups");
    await t.follow("blog/production");
    await t.main.locator("a", { hasText: "Restore" }).first().click();
    await t.press("Restore on gateway", t.drawer);
    await t.closed();
    await t.toast("is restored and runs on gateway");
  });
  await u("images move, and it can be read how far", "fine", async (t) => {
    await t.go("#/storage/destinations/use-images");
    await t.drawer.getByText("cluster", { exact: true }).click();
    await t.press("Move", t.drawer);
    await t.sees("Moving images to cluster");
    await t.follow("Log");
    await t.sees("Copy", t.drawer);
    await t.press("Close", t.drawer);
    await t.toast("Images go to cluster");
  });
  await u("a destination in use isn't removed, one that isn't is", "one", async (t) => {
    await t.go("#/storage/destinations/remove-offsite");
    await t.sees("It's still used for", t.drawer);
    assert.equal(await t.drawer.getByRole("button", { name: "Remove it" }).count(), 0);
  });
  await u("an app moves, and its old data is listed", "fine", async (t) => {
    await t.go("#/apps/notes/production/sqlite");
    await t.follow("Move to another node");
    await t.drawer.getByLabel("To", { exact: true }).selectOption("mtl-1");
    await t.press("Move to mtl-1", t.drawer);
    await t.sees("Moving notes/production to mtl-1");
    await t.toast("notes/production runs on mtl-1");
    await t.sees("Left behind");
    await t.sees("If mtl-1 is lost");
  });
  await u("back to a moment, and not to one that isn't there", "trouble", async (t) => {
    await t.go("#/apps/photos/production/sqlite/restore");
    const when = t.drawer.getByLabel("Moment, in your time");
    await when.fill("2020-01-01T10:00:00");
    await t.sees("The copy starts", t.drawer);
    assert(await t.drawer.getByRole("button", { name: "Restore and download" }).isDisabled());
    await when.fill(new Date(Date.now() - 3 * 86_400_000).toISOString().slice(0, 19));
    await t.press("Restore and download", t.drawer);
    await t.toast("is downloaded");
  });
  await u("a lost node: moved by hand", "trouble", async (t) => {
    await t.follow("analytics/production");
    await t.follow("Move it now");
    await t.sees("isn't in the copy", t.drawer);
    await t.drawer.getByRole("button", { name: /^Move to/ }).click();
    await t.toast("analytics/production runs on");
    await t.sees("may still run");
  });
  await u("a node is taken out, and not with one away", "fine", async (t) => {
    await t.go("#/storage/cluster");
    await t.follow("tor-2");
    await t.follow("Take it out", t.drawer);
    await t.press("Take it out", t.drawer);
    await t.sees("being emptied");
    await t.toast("tor-2 is out of the cluster");
    await t.go("#/storage/cluster/nodes/tor-1/drain");
    await t.sees("Three nodes are the fewest", t.drawer);
    assert(await t.drawer.getByRole("button", { name: "Take it out" }).isDisabled());
  });
  await u("a cluster is made, with no copy outside", "nodes", async (t) => {
    await t.go("#/storage/cluster");
    await t.follow("Create a cluster");
    await t.p.getByLabel("tor-1").first().uncheck();
    await t.sees("of at least three");
    assert(await t.p.getByRole("button", { name: "Create the cluster" }).isDisabled());
    await t.p.getByLabel("tor-1").first().check();
    await t.press("Create the cluster");
    await t.sees("There is no copy outside the cluster");
    await t.toast("The cluster is ready");
  });
  await u("a bucket, a linked app and a key", "fine", async (t) => {
    await t.go("#/storage/buckets/new");
    await t.drawer.getByLabel("Name", { exact: true }).fill("uploads");
    await t.press("Create it", t.drawer);
    await t.sees("Nothing uses it yet");
    await t.follow("Link an app");
    await t.press("Link it", t.drawer);
    await t.closed();
    await t.sees("UPLOADS_*");
    await t.follow("Key for something else");
    await t.drawer.getByLabel("What for").fill("laptop");
    await t.press("Make it", t.drawer);
    await t.sees("it isn't shown again", t.drawer);
    await t.follow("I saved it", t.drawer);
    await t.closed();
    await t.go("#/storage/buckets/uploads/settings/delete");
    await t.sees("Unlink first", t.drawer);
  });
  await u("files: a folder, uploads, one that breaks, deleting", "fine", async (t) => {
    await t.go("#/storage/buckets/photos");
    await t.follow("2027");
    await t.follow("01");
    await t.sees("first-snow.jpg");
    await t.p.getByLabel("Files to upload").setInputFiles([{ name: "a.txt", mimeType: "text/plain", buffer: Buffer.alloc(5000) }, { name: "broken.bin", mimeType: "x/y", buffer: Buffer.alloc(9000) }]);
    await t.sees("The connection broke");
    await t.press("Go on");
    await t.p.getByRole("link", { name: "broken.bin" }).waitFor();
    await t.p.getByLabel("Names here that begin with").fill("first");
    assert.equal(await t.main.getByTestId("bucket-files").getByText("a.txt").count(), 0);
    await t.p.getByLabel("Names here that begin with").fill("");
    await t.p.getByLabel("Select a.txt").check();
    await t.sees("1 file selected");
    await t.follow("first-snow.jpg");
    await t.sees("https://photos.example.com/2027/01/first-snow.jpg", t.drawer);
    await t.press("Delete", t.drawer);
    await t.p.locator("dialog[open]").last().getByRole("button", { name: "Delete", exact: true }).click();
    await t.closed();
    assert.equal(await t.main.getByTestId("bucket-files").getByText("first-snow.jpg").count(), 0);
  });
  await u("after a rebuild, what differs is settled", "rebuilt", async (t) => {
    await t.go("#/storage/docktrine");
    await t.press("Keep what runs");
    await t.press("Stop it");
    await t.follow("Restore it");
    await t.sees("daily");
    await t.go("#/storage/docktrine");
    await t.main.getByText("wiki/preview-88").waitFor({ state: "detached" });
    await t.follow("Get it");
    await t.drawer.getByLabel("Type it").fill(await t.drawer.getByTestId("words").innerText());
    await t.press("Download", t.drawer);
    await t.main.getByText("Get a new recovery kit").waitFor({ state: "detached" });
  });
  await u("who can only look has nothing to press", "viewer", async (t) => {
    for (const to of [...tabs, "#/storage/buckets/photos/settings", "#/apps/notes/production/sqlite", "#/storage/destinations/new"]) {
      await t.go(to);
      const labels = await t.main.locator("button, a").evaluateAll((all) => all.map((e) => e.textContent.trim()).filter((x) => /^(Add|Change|Create|Delete|Remove|Restore|Move|Upgrade|Link an|Upload|Get|Set|Back up|Test)\b/.test(x)));
      assert.deepEqual(labels, [], to);
      assert.equal(await t.drawer.count(), 0, to);
    }
  });
}
if (only !== "screens") {
  const s = await open("fine", 1440, "light", "#/storage", false);
  try {
    await s.page.getByLabel("Install to show").selectOption("new");
    await s.page.getByText("has no copy of its own database").waitFor();
    await s.page.getByRole("button", { name: "Phone" }).click();
    await s.page.frameLocator("iframe").getByText("has no copy of its own database").waitFor();
    assert.equal(await s.page.frameLocator("iframe").getByLabel("Install to show").count(), 0);
    console.log("ok   the prototype's own bar");
  } catch (e) { failed++; console.log(`FAIL the bar: ${e.message}`); }
  await s.close();
}
await browser.close();
console.log(failed ? `${failed} failed` : "All fine");
process.exit(failed ? 1 : 0);
