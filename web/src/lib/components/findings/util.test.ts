// npm test (Node's own runner; it strips the types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { epss, feedsLine, scannerLine } from "./util.ts";

test("formats EPSS as a percentage", () => {
  assert.equal(epss(0.94321), "94%");
  assert.equal(epss(0.0123), "1.2%");
});

test("says where KEV and EPSS stand", () => {
  assert.match(feedsLine({ scanning: true }), /fetched once a day/);
  assert.match(feedsLine({ scanning: true, feeds: { attempted_at: "", error: "offline" } }), /couldn't be fetched \(offline\)/);
  assert.equal(
    feedsLine({ scanning: true, feeds: { attempted_at: "", fetched_at: "x", kev_version: "2026.12.19", epss_date: "2026-12-19" } }),
    "Exploitation data from CISA KEV 2026.12.19 and EPSS of 2026-12-19."
  );
});

test("says where the scanner stands", () => {
  const s = { running: false, images: 3, scanned: 3, failed: 0, db_updated_at: "2026-12-19T01:00:00Z" };
  assert.deepEqual(scannerLine(s), { text: "All 3 images in the registry are scanned", tone: "ok" });
  assert.equal(scannerLine({ ...s, scanned: 1 }).text, "1 of 3 images scanned");
  assert.equal(scannerLine({ ...s, failed: 1 }).tone, "bad");
  assert.match(scannerLine({ ...s, db_error: "x" }).text, /older one/);
  assert.match(scannerLine({ running: false, images: 3, scanned: 0, failed: 3, db_error: "no space left" }).text, /Nothing is scanned/);
  // Running says so, whatever failed before
  assert.equal(scannerLine({ ...s, running: true, scanned: 1, failed: 2 }).text, "Scanning: 1 of 3 images done");
  assert.match(scannerLine({ running: true, images: 3, scanned: 0, failed: 3, db_error: "x" }).text, /Fetching/);
});
