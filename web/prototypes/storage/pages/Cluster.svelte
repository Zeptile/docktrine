<script lang="ts">
  // The store on one's own nodes: what's at risk, its nodes, the copy
  // outside it, and its upkeep
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import Progress from "$lib/components/ui/Progress.svelte";
  import Readout from "$lib/components/ui/Readout.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Summary from "$lib/components/ui/Summary.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import type { Level } from "$lib/components/ui/state";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Network, Plus } from "lucide-svelte";
  import type { ClusterNode } from "../model";
  import { enc, go, may, now, plural, run, s } from "../store.svelte";
  import Fill from "../ui/Fill.svelte";

  let { item }: { item: string[] } = $props();
  const here = "#/storage/cluster";
  const close = () => go(here);
  let c = $derived(s.i.cluster);
  let busy = $derived(!!s.ops.cluster);
  const NODE: Record<ClusterNode["state"], { level: Level; text: string }> = { preparing: { level: "busy", text: "getting ready" }, joining: { level: "busy", text: "filling up" }, active: { level: "ok", text: "fine" }, away: { level: "bad", text: "doesn't answer" }, draining: { level: "busy", text: "being emptied" }, empty: { level: "off", text: "empty" } };

  let node = $derived(item[0] === "nodes" ? c?.nodes.find((n) => n.node === item[1]) : undefined);
  let act = $derived(item[2]);
  let base = $derived(`${here}/nodes/${enc(node?.node ?? "")}`);
  let free = $derived(s.i.nodes.filter((n) => !c?.nodes.some((x) => x.node === n) && !s.i.away.includes(n)));

  let adding = $state({ node: "", path: "/srv/store", limit: 250, site: "" });
  let days = $state("30");
  let to = $state("");
  let scope = $state("all");
  let filled = "";
  $effect(() => {
    if (item.join("/") === filled) return;
    filled = item.join("/");
    adding = { node: free[0] ?? "", path: "/srv/store", limit: 250, site: node?.site ?? "" };
    to = c?.outside?.to ?? s.i.destinations.find((d) => d.kind === "s3")?.name ?? "";
    days = String(c?.outside?.days ?? 30);
  });

  function add() {
    const { node: name, path, limit, site } = adding, old = act === "replace" ? node : undefined;
    const n: ClusterNode = { node: name, site, state: "joining", used: 0, limit: limit * 1024 ** 3, path, link: "direct" };
    c!.nodes.push(n);
    close();
    run("cluster", old ? `Putting ${name} in the place of ${old.node}` : `Adding ${name}`, ["Check", "Join", "Move data", "Count the copies"], () => {
      if (old) { c!.nodes = c!.nodes.filter((x) => x.node !== old.node); c!.risk = undefined; }
      Object.assign(c!.nodes.find((x) => x.node === name)!, { state: "active", used: c!.used * 0.6, snapshot_at: now() });
      toast(`${name} holds its share`);
    }, "For the first 10 minutes nothing is seen to move. The cluster stays in use.");
  }
  function drain() {
    const name = node!.node;
    node!.state = "draining";
    close();
    run("cluster", `Emptying ${name}`, ["Check", "Move its data", "Count the copies", "Let it go"], () => { c!.nodes = c!.nodes.filter((x) => x.node !== name); toast(`${name} is out of the cluster`); }, "Until it's let go, calling it off puts it back.");
  }
  const upgrade = () => { close(); run("cluster", `Upgrading to ${c!.next}`, ["Snapshot", ...c!.nodes.map((n) => n.node)], () => { Object.assign(c!, { version: c!.next, next: undefined }); toast("The cluster is upgraded"); }, "One node at a time, each healthy before the next."); };
  const repair = () => run("cluster", "Checking every object", ["Read and compare", "Repair"], () => { c!.repaired_at = now(); toast("Every object is whole"); });
  let left = $derived((c?.nodes.length ?? 0) - 1);
</script>

{#snippet fields(f: typeof adding)}
  <div class="grid sm:grid-cols-2 gap-4">
    <div><label class="label" for="c-node">Node</label><select id="c-node" class="input" bind:value={f.node}>{#each free as n}<option>{n}</option>{/each}</select></div>
    <div><label class="label" for="c-site">Site</label><input id="c-site" class="input" list="sites" placeholder="Toronto" bind:value={f.site} /><datalist id="sites">{#each [...new Set(c?.nodes.map((n) => n.site))] as x}<option>{x}</option>{/each}</datalist><p class="hint">What fails together, such as a building.</p></div>
    <div><label class="label" for="c-path">Directory</label><input id="c-path" class="input font-mono" bind:value={f.path} /></div>
    <div><label class="label" for="c-limit">Use at most, in GiB</label><input id="c-limit" class="input" type="number" min="10" bind:value={f.limit} /></div>
  </div>
{/snippet}

{#if !c}
  {@const enough = s.i.nodes.length >= 3}
  <Empty title={enough ? "No cluster yet" : "A cluster takes three nodes"} icon={Network}>
    {enough ? "Three copies of everything on your own nodes, in use while one of them is away. Apps can have buckets in it." : `You have ${plural(s.i.nodes.length, "machine")}. Until then, outside S3 does the same jobs: backups, copies of databases, and buckets. Two nodes can also keep each other's backups.`}
    {#snippet action()}{#if may()}<Button href={enough ? `${here}/new` : "#/storage/destinations/new"}>{enough ? "Create a cluster" : "Add outside S3"}</Button>{/if}{/snippet}
  </Empty>
{:else}
  <div class="space-y-8">
    {#if s.ops.cluster || c.risk || !c.outside || c.outside.hold}
      <div class="space-y-3">
        {#if s.ops.cluster}<Progress running={s.ops.cluster} log="{here}?log=cluster" />{/if}
        {#if c.risk}<Alert kind="warning"><strong>{bytes(c.risk.bytes)}</strong> {c.risk.text}</Alert>{/if}
        {#if !c.outside}<Alert kind="warning"><strong>There is no copy outside the cluster.</strong> Its three copies don't help against a mistake, a bug, or losing all sites.<div class="mt-2.5"><Button size="sm" variant="outline" href="{here}/outside">Set one up</Button></div></Alert>{/if}
        {#if c.outside?.hold}<Alert kind="warning"><strong>{c.outside.hold.gone.toLocaleString("en")} of {c.outside.hold.of.toLocaleString("en")} files in {c.outside.hold.bucket} are gone at once.</strong> Their copies in {c.outside.to} stay until someone says it was meant.
          {#if may()}<div class="mt-2.5 flex flex-wrap gap-2"><Button size="sm" variant="outline" href="{here}/restore">Get them back</Button><Button size="sm" variant="outline" onclick={() => { c!.outside!.hold = undefined; toast("Their copies are deleted in 30 days"); }}>It was meant</Button></div>{/if}</Alert>{/if}
      </div>
    {/if}
    <Summary>
      <Readout id="copies" label="With three copies" value={c.risk ? `${Math.floor(100 * (1 - c.risk.bytes / c.used))}%` : "All"} tone={c.risk ? "text-warning" : ""} />
      <Readout id="nodes" label="Nodes" value={c.nodes.filter((n) => n.state === "active").length} of="of {c.nodes.length} fine" />
      <Readout id="used" label="Stored" value={bytes(c.used)} of="of {bytes(c.usable)}" />
      <Readout id="full" label="Full in" value={c.full_in ?? ""} of={c.full_in ? "days" : "not soon"} />
    </Summary>
    <Section title="Nodes">
      {#snippet actions()}{#if may()}<Button size="sm" variant="outline" disabled={busy || !free.length} href={busy || !free.length ? undefined : `${here}/add`}><Plus /> Add a node</Button>{/if}{/snippet}
      <Table columns={[{ id: "node", label: "Node" }, { id: "state", label: "State", card: "corner" }, { id: "used", label: "Holds" }, { id: "link", label: "Reached", wide: true }, { id: "snap", label: "Index saved" }]} data-testid="nodes">
        {#each c.nodes as n (n.node)}
          <tr class="group relative">
            <Cell col="node"><a href="{here}/nodes/{enc(n.node)}" class="font-medium group-hover:text-link after:absolute after:inset-0 [overflow-wrap:anywhere]">{n.node}</a><span class="block text-[12px] font-normal text-muted-foreground">{n.site}</span></Cell>
            <Cell col="state"><State level={NODE[n.state].level} text={NODE[n.state].text} note={n.since ? `for ${timeAgo(n.since).replace(" ago", "")}` : undefined} /></Cell>
            <Cell col="used"><Fill used={n.used} total={n.limit} /></Cell>
            <Cell col="link">{n.link === "direct" ? "directly" : "through the gateway"}</Cell>
            <Cell col="snap" class="whitespace-nowrap text-muted-foreground">{n.snapshot_at ? timeAgo(n.snapshot_at) : ""}</Cell>
          </tr>
        {/each}
      </Table>
      {#if c.nodes.some((n) => n.link === "gateway")}<p class="hint">Nodes reached through the gateway are cut off while it's down.</p>{/if}
    </Section>
    <div class="space-y-3">
      <Setting title="Copy outside the cluster">
        {#snippet badge()}<span class="font-normal text-[13px]">{#if c.outside}<State level={c.outside.level} text="{c.outside.behind} behind" />{:else}<State level="bad" text="none" />{/if}</span>{/snippet}
        {#if c.outside}<p>Everything goes to {c.outside.to} too{c.outside.waiting ? `; ${bytes(c.outside.waiting)} wait` : ""}. Deleted files stay there for {c.outside.days} days.</p>{:else}<p>Losing the cluster loses what's in it.</p>{/if}
        {#snippet action()}{#if may()}<div class="flex flex-wrap gap-2">{#if c.outside}<Button size="sm" variant="outline" href="{here}/restore">Restore</Button>{/if}<Button size="sm" variant="outline" href="{here}/outside">{c.outside ? "Change" : "Set it up"}</Button></div>{/if}{/snippet}
      </Setting>
      <Setting title="Check of every object">
        {#snippet badge()}<span class="font-normal text-[13px]">{timeAgo(c.repaired_at)}</span>{/snippet}
        <p>Each week every copy is read and compared, and a damaged one is replaced.</p>
        {#snippet action()}{#if may()}<Button size="sm" variant="outline" disabled={busy} onclick={repair}>Check now</Button>{/if}{/snippet}
      </Setting>
      <Setting title="Version">
        {#snippet badge()}<span class="font-normal text-[13px]">Garage {c.version}</span>{/snippet}
        <p>{c.next ? `${c.next} was tried with this Docktrine.` : "The newest one that was tried with this Docktrine."}</p>
        {#snippet action()}{#if may() && c.next}<Button size="sm" variant="outline" disabled={busy || c.nodes.some((n) => n.state === "away")} href={busy ? undefined : `${here}/upgrade`}>Upgrade</Button>{/if}{/snippet}
      </Setting>
    </div>
    <p class="footnote">The cluster runs <a href="https://garagehq.deuxfleurs.fr" target="_blank" rel="noreferrer" class="text-link hover:underline">Garage</a> by Deuxfleurs, unmodified and in containers of its own. Its licence is AGPL-3.0, and <a href="https://git.deuxfleurs.fr/Deuxfleurs/garage" target="_blank" rel="noreferrer" class="text-link hover:underline">its source is here</a>.</p>
  </div>

  <Drawer open={!!node && !act} title={node?.node ?? ""} subtitle={node?.site} onclose={close}>
    {#if node}
      <div class="space-y-8">
        {#if node.state === "away"}<Alert><strong>It doesn't answer for {timeAgo(node.since).replace(" ago", "")}.</strong> {node.note}. If it comes back, it catches up by itself.</Alert>{/if}
        <Facts bare>
          <Fact label="State"><p><State level={NODE[node.state].level} text={NODE[node.state].text} /></p></Fact>
          <Fact label="Holds"><Fill used={node.used} total={node.limit} /></Fact>
          <Fact label="Directory"><p class="font-mono text-[13px] [overflow-wrap:anywhere]">{node.path}</p></Fact>
          <Fact label="Index saved"><p>{node.snapshot_at ? timeAgo(node.snapshot_at) : "not yet"}</p><p class="text-[12px] text-muted-foreground">every 6 hours, and checked</p></Fact>
        </Facts>
        <Section title="Reaches the others" level={3}>
          <Table columns={[{ id: "to", label: "Node" }, { id: "how", label: "How" }, { id: "ms", label: "Delay", align: "right" }]}>
            {#each c.nodes.filter((n) => n !== node) as n, i (n.node)}{@const hub = n.link === "gateway" || node.link === "gateway"}
              <tr><Cell col="to" class="font-medium">{n.node}</Cell><Cell col="how">{#if n.state === "away" || node.state === "away"}<State level="bad" text="not now" />{:else}<State level={hub ? "warn" : "ok"} text={hub ? "through the gateway" : "directly"} />{/if}</Cell><Cell col="ms">{n.state === "away" || node.state === "away" ? "" : `${(hub ? 24 : 2) + i * 9} ms`}</Cell></tr>
            {/each}
          </Table>
        </Section>
      </div>
    {/if}
    {#snippet actions()}{#if may() && node}<Button variant="outline" disabled={busy} href={busy ? undefined : `${base}/replace`}>{node.state === "away" ? "It won't come back" : "Replace it"}</Button>{#if node.state !== "away"}<Button variant="outline" disabled={busy} href={busy ? undefined : `${base}/drain`}>Take it out</Button>{/if}{:else}<Button variant="outline" href={here}>Close</Button>{/if}{/snippet}
  </Drawer>

  <Drawer open={may() && !!node && act === "drain"} title="Take {node?.node} out" subtitle="The cluster stays in use" onclose={close}>
    {#if node}<div class="space-y-6">
      {#if left < 3}<Alert><strong>Three nodes are the fewest.</strong> Add another one first, or replace this one.</Alert>
      {:else}
        <Section title="What happens" level={3}><Steps steps={[{ text: `${bytes(node.used)} go to the other nodes`, note: "It begins after about 10 minutes, and takes hours." }, { text: "Docktrine counts the copies", note: "It's let go only once everything has three without it." }, { text: `The cluster's files on ${node.node} are deleted` }]} /></Section>
        <Section title="Checks" level={3}><Checks checks={[{ status: c.nodes.some((n) => n.state === "away") ? "failed" : "ok", title: c.nodes.some((n) => n.state === "away") ? "Another node doesn't answer" : "Every node answers" }, { status: "ok", title: "The others have room for it", detail: `${bytes(c.usable * 0.75)} can be stored afterwards, ${bytes(c.used)} are.` }]} /></Section>
      {/if}
    </div>{/if}
    {#snippet actions()}<Button variant="outline" href={base}>Cancel</Button><Button variant="destructive" disabled={left < 3 || c.nodes.some((n) => n.state === "away")} onclick={drain}>Take it out</Button>{/snippet}
  </Drawer>

  <Drawer open={may() && ((!!node && act === "replace") || item[0] === "add")} title={node ? `Replace ${node.node}` : "Add a node"} subtitle="The cluster stays in use" onclose={close}>
    <form id="add-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); add(); }}>
      {#if !free.length}<Alert>Every node that answers is in the cluster already. Add one under <a href="#/nodes" class="text-link hover:underline">Nodes</a> first.</Alert>
      {:else}
        {@render fields(adding)}
        <Section title="Checks" level={3}><Checks checks={[{ status: "ok", title: "Its disk has room for that" }, { status: "ok", title: `It reaches ${plural(c.nodes.length - 1, "node")} directly` }, adding.site && c.nodes.some((n) => n.site === adding.site && n !== node) ? { status: "info", title: `There is a node in ${adding.site} already`, detail: "Copies go to different sites first." } : { status: "ok", title: "A site of its own" }]} /></Section>
        {#if node}<p class="footnote">{node.state === "away" ? `If ${node.node} comes back after that, it isn't let in again. Its copies are made anew from the others.` : `${node.node} goes on until the new one has everything.`}</p>{/if}
      {/if}
    </form>
    {#snippet actions()}<Button variant="outline" href={node ? base : here}>Cancel</Button><Button type="submit" form="add-form" disabled={!free.length || !adding.site.trim()}>{node ? "Replace it" : "Add it"}</Button>{/snippet}
  </Drawer>

  <Drawer open={may() && item[0] === "outside"} title="Copy outside the cluster" subtitle="Against mistakes, bugs, and losing every site" onclose={close}>
    <form id="outside-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); c!.outside = { behind: "2 minutes", level: "ok", waiting: 0, ...c!.outside, to, days: Number(days) }; toast(`The cluster is copied to ${to}`); close(); }}>
      <Choice legend="Where to" bind:value={to} options={s.i.destinations.filter((d) => d.kind !== "cluster" && d.kind !== "local").map((d) => ({ id: d.name, label: d.name, text: d.kind === "node" ? `On ${d.node}${c!.nodes.some((n) => n.node === d.node) ? ", which is part of the cluster" : ""}` : `${d.address}`, disabled: c!.nodes.some((n) => n.node === d.node) }))} />
      <div><label class="label" for="o-days">Keep deleted files there for</label><select id="o-days" class="input sm:max-w-48" bind:value={days}>{#each ["7", "30", "90"] as d}<option value={d}>{d} days</option>{/each}</select><p class="hint">If more than a tenth of a bucket goes at once, they stay until you say it was meant.</p></div>
      <p class="footnote">About {bytes(c.used)} now, and what changes from then on. It's encrypted on the gateway before it's sent.</p>
    </form>
    {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="outside-form" disabled={!to}>Save</Button>{/snippet}
  </Drawer>

  <Drawer open={may() && item[0] === "restore"} title="Restore from {c.outside?.to}" subtitle="What was copied outside" onclose={close}>
    <form id="c-restore" class="space-y-6" onsubmit={(e) => { e.preventDefault(); const one = scope !== "all"; close(); run("cluster", one ? `Restoring ${scope}` : "Restoring everything", ["List what's missing", "Fetch and check", "Put it in place"], () => { if (c!.outside?.hold?.bucket === scope || !one) c!.outside!.hold = undefined; toast("What was missing is back"); }); }}>
      <div><label class="label" for="c-what">What</label><select id="c-what" class="input" bind:value={scope}><option value="all">Everything that's missing</option>{#each s.i.buckets as b}<option value={b.name}>The bucket {b.name}</option>{/each}</select></div>
      <Steps steps={[{ text: "The cluster is compared with the copy" }, { text: "Files that are missing here are fetched, decrypted and checked" }, { text: "They're put in place", note: "Files that are here stay as they are. Apps go on, with the same keys." }]} />
      <p class="footnote">If the whole cluster is lost, create a new one: it offers to start from this copy.</p>
    </form>
    {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="c-restore" disabled={busy}>Restore</Button>{/snippet}
  </Drawer>

  <Drawer open={may() && item[0] === "upgrade" && !!c.next} title="Upgrade to {c.next}" subtitle="From {c.version}" onclose={close}>
    <Steps steps={[{ text: "The index of every node is saved" }, { text: "One node after the other", note: "Each has to be healthy before the next. The cluster stays in use." }, { text: "If one isn't, it goes back to the version before", note: "This release allows it. Where one doesn't, it says so here." }]} />
    {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button onclick={upgrade}>Upgrade</Button>{/snippet}
  </Drawer>
{/if}
