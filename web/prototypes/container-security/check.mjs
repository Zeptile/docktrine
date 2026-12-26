// The product on the mock (mock.ts). Every screen in light and dark at three
// widths: no errors, nothing wider than the window, nothing empty. Then the
// drawers, used as someone would. "node check.mjs screens" or "use" runs one
// half, "node check.mjs 390" the screens at one width. SHOTS=<directory> keeps a picture of each screen.
import assert from "node:assert/strict";
import { mkdirSync } from "node:fs";
import { browser, open } from "./browser.mjs";

const only = Number(process.argv[2]) ? "screens" : process.argv[2];
const widths = Number(process.argv[2]) ? [Number(process.argv[2])] : [1440, 820, 390];
const shots = process.env.SHOTS;
if (shots) mkdirSync(shots, { recursive: true });
const env = (app, rest = "/security") => `#/apps/${app}/production${rest}`;
const node = (name, rest = "") => `#/security/nodes/${name}${rest}`;
// The names of the view "long" (mock.ts)
const LONG = { node: "production-eu-central-1a.compute.internal.example.com", app: "customer-billing-and-invoicing-service", quarantined: "internal-knowledge-base-and-runbooks" };
// By what the session sees (mock.ts): "" is everything at once
const screens = {
  "": [
    "#/security", "#/security/nodes", "#/security/apps", "#/security/gateway", "#/security/nodes/nothing",
    ...["", "/ports", "/minimum", "/container-billing-production-7", "/container-portainer_agent", "/container-node-exporter", "/container-gone"].map((r) => node("tor-1", r)),
    node("tor-2"), node("tor-2", "/minimum"), node("hel-1"), node("hel-1", "/ports"), node("mtl-1"),
    ...["notes", "shop", "metrics", "analytics", "forum", "runner", "photos", "crm", "feeds", "billing", "wiki", "status-page"].map((a) => env(a)),
    ...["notes", "shop", "blog", "runner"].map((a) => env(a, "/security/try")), env("photos", "/security/try-again"),
    env("billing", "/security/quarantine"), env("wiki", ""), env("wiki", "/shell"), env("wiki", "/backups"), env("wiki", "/security/lift"),
    env("blog", "/configure"), env("shop", "/configure"), "#/launch", "#/dashboard", "#/apps", "#/nodes", "#/containers", "#/network/nodes/tor-1", "#/shell/tor-2/wikitor20000",
  ],
  fine: ["#/security", "#/security/nodes"], empty: ["#/security"], slow: ["#/security", "#/security/nodes", node("tor-1")],
  error: ["#/security", node("tor-1"), env("notes")], viewer: ["#/security", node("tor-1"), env("notes"), env("wiki")],
  long: [
    "#/security", "#/security/nodes", "#/security/apps", ...["", "/ports", "/minimum", `/container-${LONG.app}-production-7`].map((r) => node(LONG.node, r)),
    env(LONG.app), env(LONG.quarantined), env(LONG.quarantined, "/security/lift"), env(LONG.app, "/security/quarantine"), "#/dashboard", "#/apps", "#/nodes", "#/containers", `#/network/nodes/${LONG.node}`,
  ],
};
let failed = 0;

async function everyScreen(width, theme, view) {
  const s = await open(width, theme, view);
  for (const to of screens[view]) {
    await s.go(to);
    const found = await s.page.evaluate(() => {
      const box = document.querySelector("dialog[open]") ?? document.querySelector("main");
      const past = [...box.querySelectorAll("button, a, input, select, p, h1, h2, h3, td, dd")].filter((e) => {
        const r = e.getBoundingClientRect();
        return r.width && r.right > innerWidth + 1 && !e.closest("nav, .truncate, .overflow-x-auto");
      });
      return { over: document.documentElement.scrollWidth - innerWidth, past: past.map((e) => e.textContent.trim().slice(0, 40)), text: box.innerText.trim().length };
    });
    if (shots && view !== "slow") await s.page.screenshot({ timeout: 10_000, path: `${shots}/${view || "all"}${to.replace(/[^a-z0-9]+/gi, "-")}-${width}-${theme}.png`, fullPage: !(await s.page.locator("dialog[open]").count()) }).catch(() => console.log(`no picture of ${to} at ${width} ${theme} ${view}`));
    const wrong = [found.over > 0 && `${found.over}px too wide`, found.past.length && `past the edge: ${found.past}`, found.text < 20 && "empty", ...s.errors.splice(0)].filter(Boolean);
    if (wrong.length) { failed++; console.log(`FAIL ${width} ${theme} ${view} ${to}: ${wrong.join("; ")}`); }
  }
  await s.close();
  console.log(`${screens[view].length} screens at ${width} ${theme} ${view}`);
}

async function use(name, width, run, view) {
  const s = await open(width, "light", view);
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
    await p.getByText(/own ports of tor-1 are closed/).waitFor();
    await p.getByTestId("settings").getByRole("link", { name: "Who connects" }).waitFor();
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
    await p.getByText("The minimum of tor-2 is off").waitFor();
    await p.getByTestId("checks").getByRole("link", { name: "Set one" }).waitFor();
  }],
  ["accepting a container takes a reason", 1440, async (p, go) => {
    await go("#/security/nodes/tor-1");
    await p.getByTestId("containers").getByRole("row", { name: /portainer_agent/ }).getByRole("link").click();
    assert(await button(p, "Accept").isDisabled());
    await dialog(p).getByLabel("Why it's fine").fill("Until Portainer is gone");
    await button(p, "Accept").click();
    await p.getByText("portainer_agent is accepted").waitFor();
    await p.getByText("Accepted: portainer_agent, by sam").waitFor();
    assert.equal(await p.getByTestId("containers").getByRole("row", { name: /portainer_agent/ }).count(), 0);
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
    await p.locator('[data-item^="reboot"]').getByRole("link", { name: "tor-2" }).waitFor();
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
    await p.getByTestId("quarantined").getByText("Its hostnames don't answer").waitFor();
    assert.equal(await dialog(p).count(), 0);
  }],
  ["in quarantine nothing deploys, and lifting says what wasn't changed", 1440, async (p, go) => {
    await go("#/apps/wiki/production");
    await p.getByTestId("quarantined").waitFor();
    for (const name of ["Redeploy", "Configure"]) assert(await p.getByRole("button", { name }).isDisabled(), name);
    await go("#/apps/wiki/production/security");
    await p.getByTestId("reads").getByRole("row", { name: /SMTP_PASSWORD/ }).getByText("Changed", { exact: true }).waitFor();
    await p.getByRole("link", { name: "Lift" }).click();
    await dialog(p).getByText("Not changed since: SESSION_SECRET and wiki-db").waitFor();
    await dialog(p).getByRole("radio", { name: /same containers/ }).click();
    await button(p, "Let them go on").click();
    await p.getByText("wiki/production goes on").waitFor();
    await p.getByTestId("quarantined").waitFor({ state: "detached" });
  }],
  ["on a phone the open tab is in view", 390, async (p, go) => {
    for (const to of ["#/apps/shop/production/security", "#/security/apps"]) {
      await go(to);
      const b = await p.locator("main nav a[aria-current]").boundingBox();
      assert(b.x >= 0 && b.x + b.width <= 390, `${to} at ${b.x}`);
    }
  }],
  ["a viewer has no buttons that change something", 1440, async (p, go) => {
    for (const to of [env("wiki"), env("photos"), node("tor-1"), "#/security"]) {
      await go(to);
      for (const name of [/^Lift$/, /^Quarantine /, /^Destroy/, /[Tt]ry/, /^Change$/, /^Close them$/, /^Redeploy$/]) for (const role of ["button", "link"]) assert.equal(await p.locator("main").getByRole(role, { name }).count(), 0, `${name} on ${to}`);
    }
    await go("#/security");
    await p.getByTestId("apps").waitFor();
    assert.equal(await p.getByTestId("summary").count(), 0);
  }, "viewer"],
  ["a zero isn't shown before every node answered", 1440, async (p, go) => {
    await go("#/security");
    await p.getByText(/^Looking at/).waitFor();
    assert.match(await p.getByTestId("summary").innerText(), /To improve\s*–/i);
    assert.equal(await p.getByText("Nothing needs attention").count(), 0);
  }, "slow"],
  ["what couldn't be loaded says so under the name, and can be tried again", 1440, async (p, go) => {
    await go("#/security");
    const [name, alert] = [await p.getByRole("heading", { level: 1 }).boundingBox(), await p.getByRole("alert").boundingBox()];
    assert(alert.y > name.y + name.height);
    await Promise.all([p.waitForRequest((r) => r.url().endsWith("/api/nodes")), p.getByRole("button", { name: "Try again" }).click()]);
  }, "error"],
  ["the lamp of a long text is at its first line", 390, async (p, go) => {
    await go("#/security/apps");
    const row = p.getByTestId("apps").getByRole("row", { name: /billing/ });
    const lamp = await row.locator(".light").last().boundingBox();
    const text = await row.getByText("Has a way to its node it wasn't given").boundingBox();
    assert(text.height > 30, "one line");
    assert(lamp.y + lamp.height < text.y + text.height / 2 + 2);
  }],
  ["all is well says so, once it's known", 1440, async (p, go) => {
    await go("#/security");
    await p.getByText("Nothing needs attention").waitFor();
  }, "fine"],
  ["what a deploy sends has the profile, without what it doesn't take", 1440, async (p, go) => {
    await go("#/apps/runner/production/configure");
    await p.getByRole("radio", { name: /^Default/ }).click();
    const [sent] = await Promise.all([p.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/deployments")), p.getByRole("button", { name: "Deploy changes" }).click()]);
    assert.deepEqual(sent.postDataJSON().security, { profile: "default", user: "101", sandbox: "gvisor" });
    await p.getByRole("button", { name: "Redeploy" }).waitFor();
    await go("#/apps/metrics/production/configure");
    const [kept] = await Promise.all([p.waitForRequest((r) => r.method() === "POST" && r.url().endsWith("/deployments")), p.getByRole("button", { name: "Deploy changes" }).click()]);
    assert.deepEqual(kept.postDataJSON().host_ports, ["9100/tcp"]);
  }],
  ["a new app has Default, unless someone chooses", 1440, async (p, go) => {
    await go("#/launch");
    await p.getByRole("button", { name: "Choose something else" }).click();
    assert(await p.getByRole("radio", { name: /^Default/ }).isChecked());
  }],
  ["containers in quarantine have no buttons", 1440, async (p, go) => {
    await go("#/containers");
    await p.locator("main select").first().selectOption({ label: "tor-2" });
    await p.getByText(/wiki\/production is in quarantine, so/).waitFor();
    assert.equal(await p.getByRole("button", { name: /(Stop|Start|Restart) wiki/ }).count(), 0);
    assert(await p.getByRole("button", { name: /Stop blog/ }).count());
  }],
];

const jobs = [
  ...(only === "use" ? [] : widths.flatMap((w) => ["light", "dark"].flatMap((t) => Object.keys(screens).map((v) => () => everyScreen(w, t, v))))),
  ...(only === "screens" ? [] : uses.map((u) => () => use(...u))),
];
// A few at a time: each is a browser session of its own
await Promise.all(Array.from({ length: shots ? 3 : 6 }, async () => { for (let j = jobs.shift(); j; j = jobs.shift()) await j(); }));
await browser.close();
console.log(failed ? `${failed} failed` : "all passed");
process.exit(failed ? 1 : 0);
