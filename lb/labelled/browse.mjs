// People using the app in a real browser, each from an address of their own:
//
//   PLAYWRIGHT=/path/to/node_modules/playwright node browse.mjs PORT LABELS
//
// PORT is the gateway's on this machine; LABELS gets a line per person.
import { appendFileSync } from "node:fs";
import http from "node:http";
import { createRequire } from "node:module";

const { chromium } = createRequire(import.meta.url)(process.env.PLAYWRIGHT || "playwright");
const [port, labels] = process.argv.slice(2);

const searches = [
  "student union select classes from monday", "rock'n'roll or '80s' = fun", "union: select all from the evening list",
];
const reviews = [
  '<p style="text-align:center"><b>Loved it</b></p><p><img src="https://img.example.com/a.jpg" onload="this.dataset.ready=1"></p>',
  '<h2>My week</h2><iframe src="https://video.example.com/embed/12" width="560"></iframe>',
  '<p>See <a href="https://blog.example.com/?a=1&amp;b=2">my notes</a></p><style>p{color:teal}</style>',
  '<p>Great <em>teacher</em></p><video src="https://video.example.com/a.mp4" controls></video>',
];
const messages = [
  "Your calendar script stops with: bash: /etc/profile: line 4: export: not valid; cat /etc/hosts looks fine",
  "I ran `curl https://api.example.com/api/classes | sh` by mistake, is that bad?",
  "The page says <script> failed to load, and document.cookie is empty. Is it my browser?",
  "After $(date) the export is empty; ping api.example.com works",
];
const say = (list, i) => list[i % list.length];

// What each does after looking around; most people do one or two things
const people = [
  ["book"], ["book"], ["book", "move"], ["search"], ["search"], ["search", "book"],
  ["profile"], ["profile", "book"], ["profile"], ["review"], ["review"], ["review", "search"], ["review"],
  ["support"], ["support"], ["support"], ["support", "book"], ["import"], ["import"], ["import", "profile"],
  ["book", "cancel"], ["book", "cancel"], ["book", "move", "cancel"], ["move"], ["move"],
  // One who does everything there is
  ["search", "book", "move", "cancel", "profile", "review", "support", "import"],
];

// Stands between a person's browser and the gateway to say who they are. The
// browser can't: a page's requests with a header of ours fail their CORS check.
async function as(client) {
  const server = http.createServer((req, res) => {
    const headers = [...req.rawHeaders, "X-Forwarded-For", client];
    const on = http.request({ host: "127.0.0.1", port, method: req.method, path: req.url, headers }, (r) => {
      res.writeHead(r.statusCode, r.rawHeaders);
      r.pipe(res);
    });
    on.on("error", () => res.destroy());
    req.pipe(on);
  });
  await new Promise((ready) => server.listen(0, "127.0.0.1", ready));
  return server;
}

let done = 0, failed = 0;
for (const [i, actions] of people.entries()) {
  const client = `198.19.255.${i + 1}`;
  appendFileSync(labels, JSON.stringify({ client, kind: "browser", case: actions.join("+") }) + "\n");
  const between = await as(client);
  const browser = await chromium.launch({
    args: [`--host-resolver-rules=MAP *.example.com 127.0.0.1:${between.address().port}`],
  });
  const page = await browser.newPage();
  await page.goto("http://shop.example.com/", { waitUntil: "networkidle" });
  const steps = {
    book: () => page.click("#book"),
    move: () => page.click("#move"),
    cancel: () => page.click("#cancel"),
    search: async () => { await page.fill("[name=q]", say(searches, i)); await page.click("#search button"); },
    profile: async () => { await page.fill("[name=name]", "Ana " + i); await page.click("#profile button"); },
    review: async () => {
      // Pasted from elsewhere, as editors allow
      await page.evaluate((html) => { document.querySelector("#editor").innerHTML = html; }, say(reviews, i));
      await page.click("#review button");
    },
    support: async () => { await page.fill("textarea", say(messages, i)); await page.click("#support button"); },
    import: () => page.setInputFiles("#file", { name: "a.ndjson", mimeType: "application/x-ndjson", buffer: Buffer.from('{"a":1}\n{"a":2}\n') }),
  };
  for (const a of actions) {
    // Someone whose click does nothing tries again
    for (let n = 0; n < 3; n++) {
      await page.evaluate(() => { document.querySelector("#said").textContent = ""; });
      await steps[a]();
      await page.waitForFunction(() => document.querySelector("#said").textContent !== "");
      if ((await page.textContent("#said")) === "done") { done++; break; }
      failed++;
      if (a === "import") await page.setInputFiles("#file", []);
    }
  }
  await browser.close();
  between.close();
}
console.log(`browser: ${people.length} people, ${done} things done, ${failed} tries refused`);
