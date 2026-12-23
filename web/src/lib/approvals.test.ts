import { test } from "node:test";
import assert from "node:assert/strict";
import { fields, visible } from "./approvals.ts";

test("nothing in a request hides", () => {
  assert.equal(visible("a\u202eb\u200bc\r\u2028\u{e0041}"), "a\\u{202e}b\\u{200b}c\\u{d}\\u{2028}\\u{e0041}");
  assert.equal(visible("services:\n\tweb: é 日本"), "services:\n\tweb: é 日本");
});

test("every field is listed", () => {
  assert.deepEqual(fields(JSON.parse('{"app":"shop","Name":"x","name":"y","compose":"a:\\n  b","volumes":["/etc:/x"],"__proto__":1}')), [
    { name: "app", value: "shop" },
    { name: "Name", value: "x" },
    { name: "name", value: "y" },
    { name: "compose", value: "a:\n  b" },
    { name: "volumes", value: '[\n  "/etc:/x"\n]' },
    { name: "__proto__", value: "1" },
  ]);
  assert.deepEqual(fields(null), []);
  assert.deepEqual(fields([1]), [{ name: "body", value: "[\n  1\n]" }]);
});
