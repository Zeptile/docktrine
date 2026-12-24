import { test } from "node:test";
import assert from "node:assert/strict";
import { inline } from "./changelog.ts";

test("bold, code and links become parts", () => {
  assert.deepEqual(inline("**Keys:** run `a <b> --off`, see [docs](https://x.dev/a)."), [
    { kind: "bold", text: "Keys:" },
    { kind: "text", text: " run " },
    { kind: "code", text: "a <b> --off" },
    { kind: "text", text: ", see " },
    { kind: "link", text: "docs", href: "https://x.dev/a" },
    { kind: "text", text: "." },
  ]);
});

test("anything else stays text", () => {
  for (const s of ["plain", "<b>x</b>", "[x](javascript:alert(1))", "2 ** 3"]) {
    assert.deepEqual(inline(s), [{ kind: "text", text: s }]);
  }
});
