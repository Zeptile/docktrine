// npm test (Node's own runner; it strips the types)
import { test } from "node:test";
import assert from "node:assert/strict";
import { epss, feedsLine } from "./util.ts";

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
