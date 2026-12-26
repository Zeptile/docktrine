import { test } from "node:test";
import assert from "node:assert/strict";
import { readdirSync, readFileSync } from "node:fs";

// Keeps the pages on the shared parts (docs/ui.md). A page that moves onto
// them is added here.
const root = new URL("./components/", import.meta.url);
const files = [
  ...["Routes", "Firewall", "Network", "Security", "Access", "Databases", "Registry"].map((p) => `${p}.svelte`),
  ...["routes", "firewall", "network", "links", "security", "access", "databases", "registry", "findings", "devices", "ui"].flatMap((d) =>
    readdirSync(new URL(d, root)).filter((f) => f.endsWith(".svelte")).map((f) => `${d}/${f}`)),
];
// Tables that aren't lists: roles against permissions, and an environment's links
const ownTable = ["access/Roles.svelte", "links/EnvLinks.svelte", "ui/Table.svelte"];

const sizes = ["11px", "12px", "13px", "15px", "1.6rem"];

for (const f of files) {
  const source = readFileSync(new URL(f, root), "utf8");
  test(`${f} keeps to the text sizes`, () => {
    const odd = [...source.matchAll(/\btext-\[([\d.]+(?:px|r?em))\]/g)].map((m) => m[1]).filter((s) => !sizes.includes(s));
    assert.deepEqual(odd, []);
  });
  test(`${f} uses the shared parts`, () => {
    if (!ownTable.includes(f)) assert.doesNotMatch(source, /<table\b/, "use ui/Table.svelte");
    if (!f.startsWith("ui/")) assert.doesNotMatch(source, /class="page-title/, "use ui/PageHeader.svelte");
    if (!f.startsWith("ui/")) assert.doesNotMatch(source, /sm:grid-cols-4 sm:divide-x/, "use ui/Summary.svelte");
    if (!f.startsWith("ui/")) assert.doesNotMatch(source, /\{#snippet footer\(\)\}\s*<div class="flex (flex-wrap )?justify-end gap-2">/, "use the actions of ui/Drawer.svelte");
    if (!f.startsWith("ui/")) assert.doesNotMatch(source, /aria-label="Time range"/, "use ui/Range.svelte");
  });
}
