// Recordings of the small app, as browsers save them, for the package that
// reads them (internal/requests/testdata):
//
//   PLAYWRIGHT=/path/to/node_modules/playwright node record.mjs APP OUT chrome|firefox|playwright
//
// APP is the port `labelled app` listens on. chrome and firefox are what their
// network tab exports, sensitive data included, over HTTP/2; playwright is
// recordHar on a local setup, http://localhost:18005 and an API on 18006. FIREFOX
// is the program (firefox), CHROME one instead of Playwright's Chromium. Every
// secret typed in starts with "planted-", so a test can look for it.
import { execFileSync, spawn } from "node:child_process";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import http from "node:http";
import http2 from "node:http2";
import { createRequire } from "node:module";
import net from "node:net";
import { tmpdir } from "node:os";
import { join } from "node:path";

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const [app, out, browser] = process.argv.slice(2);
const tmp = mkdtempSync(join(tmpdir(), "docktrine-record-"));
const stops = [() => rmSync(tmp, { recursive: true, force: true, maxRetries: 5, retryDelay: 200 })];
const wait = (ms) => new Promise((r) => setTimeout(r, ms));
const listen = (s, port = 0) => new Promise((r) => s.listen(port, "127.0.0.1", () => {
  stops.push(() => s.close());
  r(s.address().port);
}));

// The app knows itself as http://shop.example.com and http://api.example.com;
// the browser sees it as shop and api
const front = (shop, api, host) => (req, res) => {
  const headers = Object.fromEntries(Object.entries(req.headers).filter(([k]) => !k.startsWith(":")));
  headers.host = host(req);
  if (headers.origin === shop) headers.origin = "http://shop.example.com";
  delete headers["accept-encoding"];
  const on = http.request({ host: "127.0.0.1", port: app, method: req.method, path: req.url, headers }, async (r) => {
    let body = Buffer.concat(await r.toArray());
    if (/javascript/.test(r.headers["content-type"])) body = Buffer.from(body.toString().replace("http://api.example.com", api));
    const h = { ...r.headers, "content-length": body.length };
    delete h.connection;
    delete h["transfer-encoding"];
    if (h["access-control-allow-origin"]) h["access-control-allow-origin"] = shop;
    if (h["set-cookie"] && shop.includes("localhost")) h["set-cookie"] = "visit=planted-visit; Path=/";
    res.writeHead(r.statusCode, h);
    res.end([204, 304].includes(r.statusCode) ? undefined : body);
  });
  req.pipe(on);
};

// HTTP/2 for any name, through a proxy: no port in the addresses
async function secure() {
  const key = join(tmp, "key.pem"), cert = join(tmp, "cert.pem");
  execFileSync("openssl", ["req", "-x509", "-newkey", "rsa:2048", "-nodes", "-keyout", key, "-out", cert, "-days", "2",
    "-subj", "/CN=example.com", "-addext", "subjectAltName=DNS:example.com,DNS:*.example.com"], { stdio: "ignore" });
  const server = http2.createSecureServer({ key: readFileSync(key), cert: readFileSync(cert), allowHTTP1: true },
    front("https://shop.example.com", "https://api.example.com", (r) => r.authority ?? r.headers[":authority"] ?? r.headers.host));
  const port = await listen(server);
  const proxy = http.createServer((_, res) => res.writeHead(502).end());
  proxy.on("connect", (req, socket) => {
    socket.on("error", () => {});
    if (!/^(\w+\.)?example\.com:443$/.test(req.url)) return socket.end("HTTP/1.1 502 No\r\n\r\n");
    const on = net.connect(port, "127.0.0.1", () => {
      socket.write("HTTP/1.1 200 OK\r\n\r\n");
      on.pipe(socket).pipe(on);
    });
    on.on("error", () => socket.destroy());
  });
  return listen(proxy);
}

// What the person does, inside the page. Runs in all three browsers
async function use(login, api) {
  const said = document.querySelector("#said");
  const until = async (f) => { for (let i = 0; i < 100 && !f(); i++) await new Promise((r) => setTimeout(r, 50)); };
  const done = async (act) => { said.textContent = ""; await act(); await until(() => said.textContent); };
  const type = (name, value) => { document.querySelector(`[name=${name}]`).value = value; };
  const click = (sel) => () => document.querySelector(sel).click();
  document.cookie = "session=planted-cookie; path=/";
  type("q", "student union select classes from monday");
  await done(click("#search button"));
  await done(click("#book"));
  await done(click("#move"));
  await done(click("#cancel"));
  type("name", "Ana é");
  await done(click("#profile button"));
  document.querySelector("#editor").innerHTML = '<p style="color:teal"><b>Loved it</b></p>';
  await done(click("#review button"));
  type("message", "The page says <script> failed; 50% & more + é");
  await done(click("#support button"));
  const send = (url, o) => fetch(url, o).then((r) => r.text(), () => {});
  // Signing in is a form the browser posts itself, not a script's request
  document.body.insertAdjacentHTML("beforeend", `<iframe name="in" hidden></iframe>
    <form id="login" method="post" target="in" action="${login}/login?next=/account" hidden>
    <input name="email" value="ana@example.com"><input name="password" value="planted-password&amp;more"></form>`);
  await new Promise((r) => { document.querySelector("[name=in]").onload = r; document.querySelector("#login").submit(); });
  const bytes = new Uint8Array([0x89, 0x50, 0x4e, 0x47, 13, 10, 26, 10, 0, 255, 254, 128]);
  const form = new FormData();
  form.append("title", "My cat");
  form.append("apiKey", "planted-form-key");
  form.append("photo", new File([bytes], "cat.png", { type: "image/png" }));
  await send(api + "/api/import", { method: "POST", credentials: "include", body: form });
  await send(api + "/api/import", { method: "POST", credentials: "include", body: new Blob([bytes], { type: "application/octet-stream" }) });
  await send(api + "/api/support", { method: "POST", credentials: "include", headers: { "Content-Type": "application/json" },
    body: JSON.stringify({ user: { name: "Ana", newPassword: "planted-json" }, note: "hello" }) });
  for (let i = 0; i < 2; i++) await send("/index.html?access_token=planted-query&page=2", {
    headers: { Authorization: "Bearer planted-bearer", "X-Api-Key": "planted-header" } });
  await send("/app.js?v=2");
  return "used";
}
const useIt = (login, api) => `(${use})(${JSON.stringify(login)}, ${JSON.stringify(api)})`;
const site = ["https://login.example.com", "https://api.example.com"];

const make = {
  async playwright() {
    const shop = "http://localhost:18005", api = "http://localhost:18006";
    await listen(http.createServer(front(shop, api, () => "shop.example.com")), 18005);
    await listen(http.createServer(front(shop, api, () => "api.example.com")), 18006);
    const b = await chromium.launch({ executablePath: process.env.CHROME });
    stops.unshift(() => b.close());
    const c = await b.newContext({ recordHar: { path: out } });
    const page = await c.newPage();
    await page.goto(shop, { waitUntil: "networkidle" });
    // A local setup has no login of its own
    await page.evaluate(useIt(api, api));
    await c.close();
  },

  async chrome() {
    const proxy = await secure();
    const debug = await listen(net.createServer());
    stops.pop()();
    // The whole browser: the headless shell has no developer tools
    const b = await chromium.launch({ executablePath: process.env.CHROME, channel: process.env.CHROME ? undefined : "chromium",
      args: [`--proxy-server=127.0.0.1:${proxy}`, `--remote-debugging-port=${debug}`, "--remote-allow-origins=*", "--ignore-certificate-errors"] });
    stops.unshift(() => b.close());
    const context = await b.newContext({ ignoreHTTPSErrors: true });
    const page = await context.newPage();
    const target = (await (await fetch(`http://127.0.0.1:${debug}/json`)).json()).find((t) => t.type === "page");
    // The developer tools are a page too: open them on the app's
    const tools = await (await b.newContext()).newPage();
    await tools.goto(`devtools://devtools/bundled/devtools_app.html?ws=127.0.0.1:${debug}/devtools/page/${target.id}&panel=network`);
    await wait(3000);
    await page.goto("https://shop.example.com/", { waitUntil: "networkidle" });
    await page.evaluate(useIt(...site));
    await wait(1000);
    const har = await tools.evaluate(async () => {
      const [HAR, Logs] = await Promise.all([import("devtools://devtools/bundled/models/har/har.js"), import("devtools://devtools/bundled/models/logs/logs.js")]);
      const log = await HAR.Log.Log.build(Logs.NetworkLog.NetworkLog.instance().requests(), { sanitize: false });
      return JSON.stringify({ log }, null, 2);
    });
    writeFileSync(out, har);
  },

  async firefox() {
    const proxy = await secure();
    const port = await listen(net.createServer());
    stops.pop()();
    writeFileSync(join(tmp, "user.js"), Object.entries({
      "marionette.port": port, "network.proxy.type": 1, "network.proxy.ssl": "127.0.0.1", "network.proxy.ssl_port": proxy,
      "network.proxy.http": "127.0.0.1", "network.proxy.http_port": proxy,
      "browser.shell.checkDefaultBrowser": false, "datareporting.policy.dataSubmissionEnabled": false,
    }).map(([k, v]) => `user_pref(${JSON.stringify(k)}, ${JSON.stringify(v)});\n`).join(""));
    const ff = spawn(process.env.FIREFOX || "firefox", ["--headless", "--no-remote", "--profile", tmp, "--marionette"],
      { stdio: "ignore", env: { ...process.env, MOZ_REMOTE_ALLOW_SYSTEM_ACCESS: "1" } });
    stops.unshift(() => new Promise((r) => { ff.on("exit", r); ff.kill(); }));
    let s;
    for (let i = 0; i < 60 && !s; i++) {
      await wait(500);
      s = await new Promise((r) => { const c = net.connect(port, "127.0.0.1", () => r(c)); c.on("error", () => r()); });
    }
    if (!s) throw new Error("firefox didn't start");
    // Marionette: "length:[type, id, error, result]"
    let buf = Buffer.alloc(0), id = 0;
    const waiting = new Map();
    s.on("data", (d) => {
      buf = Buffer.concat([buf, d]);
      for (;;) {
        const colon = buf.indexOf(":"), n = Number(buf.subarray(0, Math.max(colon, 0)).toString());
        if (colon < 0 || buf.length < colon + 1 + n) return;
        const m = JSON.parse(buf.subarray(colon + 1, colon + 1 + n));
        buf = buf.subarray(colon + 1 + n);
        if (!Array.isArray(m)) continue;
        const { ok, no } = waiting.get(m[1]);
        m[2] ? no(new Error(JSON.stringify(m[2]))) : ok(m[3]);
      }
    });
    const call = (name, args = {}) => new Promise((ok, no) => {
      waiting.set(++id, { ok, no });
      const m = JSON.stringify([0, id, name, args]);
      s.write(`${Buffer.byteLength(m)}:${m}`);
    });
    const run = async (context, script) => {
      await call("Marionette:SetContext", { value: context });
      return (await call("WebDriver:ExecuteAsyncScript", { args: [], scriptTimeout: 60000,
        script: `const done = arguments[arguments.length - 1]; (async () => { ${script} })().then(done, (e) => done("error: " + e));` })).value;
    };
    await call("WebDriver:NewSession", { acceptInsecureCerts: true });
    const panel = `const { require } = ChromeUtils.importESModule("resource://devtools/shared/loader/Loader.sys.mjs");
      const { gDevTools } = require("devtools/client/framework/devtools");
      const win = Services.wm.getMostRecentWindow("navigator:browser");
      const box = await gDevTools.showToolboxForTab(win.gBrowser.selectedTab, { toolId: "netmonitor" });`;
    console.log("firefox:", await run("chrome", panel + `return "tools open";`));
    await call("Marionette:SetContext", { value: "content" });
    await call("WebDriver:Navigate", { url: "https://shop.example.com/" });
    await wait(1500);
    console.log("firefox:", await run("content", `return await window.eval(${JSON.stringify(useIt(...site))});`));
    await wait(1500);
    const har = await run("chrome", panel + `const har = await (await box.getNetMonitorAPI()).getHar();
      return JSON.stringify(typeof har === "string" ? JSON.parse(har) : har, null, 2);`);
    if (!har.startsWith("{")) throw new Error(har);
    writeFileSync(out, har);
  },
};

try {
  await make[browser]();
} finally {
  for (const stop of stops) await stop();
}
const { entries } = JSON.parse(readFileSync(out, "utf8")).log;
console.log(`${browser}: ${entries.length} requests, ${[...new Set(entries.map((e) => e.request.httpVersion))]}`);
process.exit(0);
