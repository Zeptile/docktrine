import { test } from "node:test";
import assert from "node:assert/strict";
import { parseViewAs, viewingLabel } from "./viewas.ts";

test("only takes what it stored itself", () => {
  assert.deepEqual(parseViewAs('{"as":"user:3","back":"#/access/people/3"}'), { as: "user:3", back: "#/access/people/3" });
  assert.deepEqual(parseViewAs('{"as":"key:7","back":"https://example.com"}'), { as: "key:7", back: "#/" });
  for (const bad of [null, "", "x", "null", "3", "{}", '{"as":"node:1"}', '{"as":"user:"}', '{"as":"user:3\\nX: y"}']) assert.equal(parseViewAs(bad), null, String(bad));
});

test("says who it is", () => {
  const v = { id: 1, by: "ada" };
  assert.equal(viewingLabel({ ...v, kind: "user", name: "kai" }).who, "kai");
  assert.deepEqual(viewingLabel({ ...v, kind: "role", name: "viewer" }), { who: "the role viewer", note: "granted everywhere" });
  assert.equal(viewingLabel({ ...v, kind: "team", name: "crew" }).who, "a member of crew");
});
