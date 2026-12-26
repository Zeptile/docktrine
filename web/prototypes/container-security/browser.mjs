// What check.mjs and shots.mjs share: a browser on the prototype, at a fixed
// time so that a picture only changes when a screen does.
//   PLAYWRIGHT  playwright-core's index.mjs, if it isn't installed here
//   CHROMIUM    the browser (/usr/bin/chromium)
//   PROTOTYPE   where the prototype runs (http://localhost:5180)
const { chromium } = await import(process.env.PLAYWRIGHT ?? "playwright-core");
export const URL_ = process.env.PROTOTYPE ?? "http://localhost:5180";
export const browser = await chromium.launch({ executablePath: process.env.CHROMIUM ?? "/usr/bin/chromium" });

export async function open(width, theme, height = 900) {
  const context = await browser.newContext({ viewport: { width, height }, colorScheme: theme, reducedMotion: "reduce", timezoneId: "Europe/Stockholm", locale: "en-GB" });
  await context.clock.setFixedTime(new Date("2026-12-26T14:02:00+01:00"));
  const page = await context.newPage();
  page.setDefaultTimeout(5000);
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.message));
  page.on("console", (m) => m.type() === "error" && errors.push(m.text()));
  await page.goto(`${URL_}/#/`);
  await page.getByRole("heading", { name: "Security screens" }).waitFor();
  const go = async (to) => {
    await page.evaluate((h) => (location.hash = h), to);
    // Two frames: the page, then what its effects change (a drawer opening)
    await page.evaluate(() => new Promise((r) => requestAnimationFrame(() => requestAnimationFrame(() => setTimeout(r, 60)))));
  };
  return { page, go, errors, close: () => context.close() };
}
