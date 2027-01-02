<script lang="ts">
  // A page, as creating a database is: nodes, what each gives, and the copy
  // outside
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import { bytes } from "$lib/format";
  import { toast } from "$lib/toast";
  import { go, may, now, plural, run, s } from "../store.svelte";

  const GiB = 1024 ** 3;
  let rows = $state(s.i.nodes.map((node) => ({ node, on: node !== "gateway" && !s.i.away.includes(node), site: { tor: "Toronto", mtl: "Montréal", hel: "Helsinki" }[node.slice(0, 3)] ?? "", path: "/srv/store", limit: 250 })));
  let picked = $derived(rows.filter((r) => r.on));
  let sites = $derived(new Set(picked.map((r) => r.site.trim()).filter(Boolean)));
  // Three copies: the sum over three, and never more than the smallest site allows
  let usable = $derived.by(() => {
    const by = [...sites].map((x) => picked.filter((r) => r.site.trim() === x).reduce((n, r) => n + (r.limit || 0), 0)).sort((a, b) => a - b);
    const sum = by.reduce((n, x) => n + x, 0) / 3;
    return GiB * (by.length === 3 ? Math.min(sum, by[0]) : sum);
  });
  let outside = $state(s.i.destinations.find((d) => d.kind === "s3")?.name ?? "");
  let ready = $derived(may() && !s.i.cluster && picked.length >= 3 && picked.every((r) => r.site.trim() && r.path.startsWith("/") && r.limit >= 10));
  function create() {
    const nodes = picked.map((r) => ({ node: r.node, site: r.site, state: "active" as const, used: 0, limit: r.limit * GiB, path: r.path, link: "direct" as const, snapshot_at: now() }));
    s.i.cluster = { version: "2.1.0", nodes, used: 0, usable, repaired_at: now(), outside: outside ? { to: outside, behind: "nothing", level: "ok", waiting: 0, days: 30 } : undefined };
    if (!s.i.destinations.some((d) => d.kind === "cluster")) s.i.destinations.unshift({ name: "cluster", kind: "cluster", state: "ok", checked_at: now(), provides: { links: true, once: false, versions: false, lock: false }, bytes: 0, total: usable });
    go("#/storage/cluster");
    run("cluster", "Creating the cluster", ["Get the image", "Start on each node", "Join them", "Write and read a test"], () => toast("The cluster is ready"));
  }
</script>

<PageHeader title="Create a cluster" back={{ href: "#/storage/cluster", label: "Cluster" }}>Three copies of everything, on different nodes and, where there are enough, different sites.</PageHeader>
{#if s.i.cluster}<Alert class="mb-6">There is a cluster already.</Alert>
{:else if rows.length < 3}<Alert class="mb-6"><strong>A cluster takes three nodes, and there {rows.length === 1 ? "is" : "are"} {rows.length}.</strong> Use <a href="#/storage/destinations/new" class="text-link hover:underline">outside S3</a> until then, or a second node's disk for backups.</Alert>{/if}
<form class="space-y-8" onsubmit={(e) => { e.preventDefault(); create(); }}>
  <Section title="Nodes">
    {#snippet lead()}What each gives. Sites are what fails together, such as a building or a provider's region.{/snippet}
    <ul class="riveted px-4 sm:px-6 py-1.5">
      {#each rows as r (r.node)}
        <li class="border-b last:border-0 py-4 grid gap-x-4 gap-y-3 md:grid-cols-[minmax(9rem,1fr)_minmax(0,3fr)] md:items-center">
          <label class="flex items-start gap-2.5 text-sm min-w-0"><input type="checkbox" class="mt-1 accent-[rgb(var(--brass))]" bind:checked={r.on} disabled={s.i.away.includes(r.node)} /><span class="min-w-0"><span class="font-medium [overflow-wrap:anywhere]">{r.node}</span><span class="block text-[12px] text-muted-foreground">{s.i.away.includes(r.node) ? "doesn't answer" : "410 GiB free"}</span></span></label>
          {#if r.on}
            <div class="grid grid-cols-2 sm:grid-cols-[1fr_1.4fr_7rem] gap-3">
              <div><label class="label" for="site-{r.node}">Site</label><input id="site-{r.node}" class="input" bind:value={r.site} /></div>
              <div class="order-last sm:order-none col-span-2 sm:col-span-1"><label class="label" for="path-{r.node}">Directory</label><input id="path-{r.node}" class="input font-mono" bind:value={r.path} /></div>
              <div><label class="label" for="limit-{r.node}">GiB, at most</label><input id="limit-{r.node}" class="input" type="number" min="10" max="410" bind:value={r.limit} /></div>
            </div>
          {/if}
        </li>
      {/each}
    </ul>
  </Section>
  <Section title="Copy outside the cluster">
    <div class="riveted px-4 sm:px-6 py-4 space-y-4">
      <div class="max-w-sm"><label class="label" for="n-outside">Everything also goes to</label><select id="n-outside" class="input" bind:value={outside}>{#each s.i.destinations.filter((d) => d.kind === "s3") as d}<option value={d.name}>{d.name}</option>{/each}<option value="">nowhere</option></select></div>
      {#if !outside}<Alert kind="warning">Three copies don't help against a mistake, a bug, or losing every site. You can add one later.</Alert>{/if}
    </div>
  </Section>
  <Section title="Checks">
    <div class="riveted px-4 sm:px-6 py-4"><Checks checks={[
      { id: "n", status: picked.length >= 3 ? "ok" : "failed", title: picked.length >= 3 ? `${plural(picked.length, "node")}, ${bytes(usable)} to use`  : `${plural(picked.length, "node")} of at least three` , detail: picked.length >= 3 ? "Every file is there three times, and the smallest site decides how much fits." : undefined },
      { id: "s", status: sites.size >= 3 ? "ok" : "warning", title: sites.size >= 3 ? "One site can be lost" : `Only ${plural(sites.size, "site")}`, detail: sites.size >= 3 ? undefined : "Losing one could take two or all three copies with it." },
      { id: "l", status: "ok", title: "The nodes reach each other directly" },
      { id: "c", status: "info", title: "The number of copies can't be changed later" },
    ]} /></div>
  </Section>
  <div class="flex flex-wrap justify-end gap-2"><Button variant="outline" href="#/storage/cluster">Cancel</Button><Button type="submit" disabled={!ready}>Create the cluster</Button></div>
</form>
