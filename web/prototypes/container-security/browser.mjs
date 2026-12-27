// A browser on the mock, each with data of its own.
//   PLAYWRIGHT  playwright-core's index.mjs, if it isn't installed here
//   CHROMIUM    the browser (/usr/bin/chromium)
//   MOCK        where it runs (http://localhost:5180)
const { chromium } = await import(process.env.PLAYWRIGHT ?? "playwright-core");
export const URL_ = process.env.MOCK ?? "http://localhost:5180";
export const browser = await chromium.launch({ executablePath: process.env.CHROMIUM ?? "/usr/bin/chromium" });

let n = 0;
export async function open(width, theme, view = "", height = 900, scale = 1, slow = view === "slow") {
  const context = await browser.newContext({ viewport: { width, height }, deviceScaleFactor: scale, colorScheme: theme, reducedMotion: "reduce", locale: "en-GB" });
  await context.addCookies([{ name: "mock", value: `${process.pid}-${n++}`, url: URL_ }, { name: "view", value: view, url: URL_ }]);
  const page = await context.newPage();
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  // Answers of 4xx and 5xx are shown by the pages, or left out by them
  page.on("console", (m) => m.type() === "error" && !m.text().startsWith("Failed to load resource") && errors.push(m.text()));
  await page.goto(`${URL_}/#/docs`, { timeout: 30_000 });
  await page.locator("main").waitFor({ timeout: 15_000 });
  const go = async (to) => {
    await page.evaluate((h) => (location.hash = h), to);
    // Until nothing loads any more, unless it never ends
    if (!slow) await page.waitForFunction(() => new Promise((r) => requestAnimationFrame(() => setTimeout(() => r(!document.querySelector("main .animate-spin, main [role=status]")), 80))), undefined, { timeout: 5000 }).catch(() => {});
    else await page.waitForTimeout(400);
  };
  return { page, go, errors, close: () => context.close() };
}
