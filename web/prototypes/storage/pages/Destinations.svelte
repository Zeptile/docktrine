<script lang="ts">
  // The places things are kept, and which of them each kind of thing goes to
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import Progress from "$lib/components/ui/Progress.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import TypeName from "$lib/components/ui/TypeName.svelte";
  import { confirmAction } from "$lib/confirm";
  import { names } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Plus } from "lucide-svelte";
  import { OWN, type Destination, type Use } from "../model";
  import { KIND, destination, destinationState, enc, go, may, now, plural, run, s, sleep, where } from "../store.svelte";
  import Fill from "../ui/Fill.svelte";
  import Several from "../ui/Several.svelte";
  import S3Fields, { ready as s3Ready, type S3 } from "./S3Fields.svelte";
  import Supports from "./Supports.svelte";

  let { item }: { item?: string } = $props();
  const here = "#/storage/destinations";
  const close = () => go(here);

  const USES: { id: Use; label: string; text: string; why: (d: Destination) => string }[] = [
    { id: "backups", label: "Backups of volumes", text: "Unless an app says otherwise.", why: () => "" },
    { id: "streams", label: "SQLite files", text: "Every change, within seconds.", why: (d) => (d.kind === "local" ? "It's the gateway's own disk" : "") },
    { id: "self", label: "Docktrine's own database", text: "Every change, within seconds.", why: (d) => (d.kind === "local" ? "It's on the disk that the copy is for" : "") },
    { id: "images", label: "Images", text: "What the built-in registry keeps.", why: (d) => (d.kind === "node" ? "Images can't be on a node's disk" : "") },
    { id: "databases", label: "Snapshots of PostgreSQL", text: "Beside those on each database's node.", why: (d) => (d.kind === "s3" || d.kind === "cluster" ? "" : "It takes outside S3 or the cluster") },
  ];
  const usesOf = (d: Destination) => [...USES.filter((u) => s.i.uses[u.id]?.includes(d.name)).map((u) => u.label), ...(s.i.cluster?.outside?.to === d.name ? ["Copy of the cluster"] : []), ...(s.i.buckets.some((b) => b.destination === d.name) ? ["Buckets"] : [])];
  const places = (u: Use) => (s.i.uses[u] ?? []).map((p) => (p === OWN ? "each app's own node" : p));

  let open = $derived(item && item !== "new" && !item.startsWith("use-") ? destination(item.replace(/^(edit|remove)-/, "")) : undefined);
  let using = $derived(USES.find((u) => `use-${u.id}` === item));

  // Adding one, or changing what opens it
  let form = $derived(may() && (item === "new" || !!item?.startsWith("edit-")));
  let kind = $state<"s3" | "node" | "cluster">("s3");
  let name = $state("");
  let f = $state<S3>({ address: "", bucket: "", prefix: "", region: "", access: "", secret: "", ca: "" });
  let node = $state("");
  let path = $state("/srv/docktrine-backups");
  let testing = $state(false);
  let refused = $state("");
  let typed = $state("");
  let filled = "";
  $effect(() => {
    if (item === filled) return;
    filled = item ?? "";
    [refused, typed, testing] = ["", "", false];
    if (item === "new") { [kind, name, node] = ["s3", "", s.i.nodes[1] ?? ""]; f = { address: "", bucket: "", prefix: "", region: "", access: "", secret: "", ca: "" }; }
    else if (form && open) { kind = open.kind === "node" ? "node" : "s3"; name = open.name; node = open.node ?? ""; path = open.path ?? path; f = { address: open.address ?? "", bucket: open.bucket ?? "", prefix: open.prefix ?? "", region: open.region ?? "", access: "", secret: "", ca: "" }; }
    if (using) picked = [...(s.i.uses[using.id] ?? [])];
  });
  let nameWrong = $derived(name && !/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/.test(name) ? "Lowercase letters, digits and dashes." : item === "new" && destination(name) ? "There is one called that." : "");
  let ready = $derived(!!name && !nameWrong && (kind === "s3" ? s3Ready(f, !!open) : !!node && path.startsWith("/")));

  async function save() {
    testing = true;
    refused = "";
    await sleep(1200);
    testing = false;
    if (kind === "s3" && /wrong/.test(f.address + f.access)) return void (refused = "The bucket answered 403: this key may not write to it.");
    const d: Destination = {
      name, kind: kind === "node" ? "node" : "s3", ...(kind === "node" ? { node, path } : { address: f.address, bucket: f.bucket, prefix: f.prefix, region: f.region }),
      state: "ok", checked_at: now(), provides: { links: kind === "s3", once: true, versions: false, lock: false }, bytes: open?.bytes ?? 0, total: kind === "node" ? 400 * 1024 ** 3 : undefined,
    };
    if (open) Object.assign(open, d);
    else s.i.destinations.push(d);
    toast(open ? `${name} is changed` : `${name} works, and can be used`);
    // A first place outside is for something
    go(item === "new" && !s.i.uses.self && kind === "s3" ? "#/storage/docktrine/setup" : `${here}/${enc(name)}`);
  }
  async function test(d: Destination) {
    d.state = "checking";
    await sleep(1200);
    const away = d.node && s.i.away.includes(d.node);
    Object.assign(d, { state: away ? "failing" : "ok", checked_at: now() });
    toast(away ? `${d.name}: ${d.message}` : `${d.name} works: a small file was written, read and deleted`, away ? "error" : "success");
  }
  async function unknown(d: Destination) {
    if (await confirmAction({ title: "Delete what Docktrine doesn't know?", message: `${plural(d.unknown!.objects, "object")}, ${bytes(d.unknown!.bytes)}. They may belong to something that a restored database has forgotten. This can't be undone.`, confirmLabel: "Delete them", danger: true })) { d.unknown = undefined; toast("They're deleted"); }
  }
  function remove(d: Destination) {
    s.i.destinations = s.i.destinations.filter((x) => x !== d);
    toast(`${d.name} is removed`);
    close();
  }

  // Which places something goes to
  let picked = $state<string[]>([]);
  let move = $state<"move" | "new">("move");
  let changed = $derived(!!using && picked.join() !== (s.i.uses[using.id] ?? []).join());
  function use() {
    const u = using!, to = [...picked], had = s.i.uses[u.id] ?? [];
    const done = () => { s.i.uses[u.id] = to; if (u.id === "backups") for (const a of s.i.apps) if (!a.destroyed) a.places = to; toast(`${u.label} go to ${names(places(u.id))}`); };
    close();
    if (u.id === "backups" || !had.length || move === "new") done();
    else run(`use-${u.id}`, `Moving ${u.label.toLowerCase()} to ${to[0]}`, ["Copy", "Compare each object", "Switch"], done, `The old ones stay in ${had[0]} for 7 days.`);
  }
</script>

<div class="space-y-8">
  {#each USES as u (u.id)}{@const op = s.ops[`use-${u.id}`]}{#if op}<Progress running={op} log="{here}?log=use-{u.id}" />{/if}{/each}

  <Section title="Destinations">
    {#snippet lead()}Backups, copies of databases and snapshots are encrypted before they're sent, so whoever runs the place can't read them.{/snippet}
    {#snippet actions()}{#if may()}<Button size="sm" href="{here}/new"><Plus /> Add a destination</Button>{/if}{/snippet}
    <Table columns={[{ id: "name", label: "Name" }, { id: "state", label: "State", card: "corner" }, { id: "where", label: "Where" }, { id: "for", label: "Used for", wide: true }, { id: "bytes", label: "Stored" }]} data-testid="destinations">
      {#each s.i.destinations as d (d.name)}
        {@const state = destinationState(d)}
        <tr class="group relative">
          <Cell col="name"><a href="{here}/{enc(d.name)}" class="font-medium group-hover:text-link after:absolute after:inset-0 [overflow-wrap:anywhere]">{d.name}</a><span class="block text-[12px] font-normal text-muted-foreground">{KIND[d.kind]}</span></Cell>
          <Cell col="state" class="whitespace-nowrap"><State level={state.level} text={state.text} /></Cell>
          <Cell col="where" class="[overflow-wrap:anywhere] {d.kind === 'cluster' ? '' : 'font-mono text-[12px]'}">{where(d)}</Cell>
          <Cell col="for" class="text-muted-foreground max-w-64">{usesOf(d).join(", ") || "nothing yet"}</Cell>
          <Cell col="bytes"><Fill used={d.bytes} total={d.total} /></Cell>
        </tr>
      {/each}
    </Table>
  </Section>

  <Section title="What goes where">
    <div class="space-y-3">
      {#each USES as u (u.id)}
        <Setting title={u.label} data-testid="use-{u.id}">
          {#snippet badge()}<span class="font-normal text-[13px] {places(u.id).length ? '' : 'text-muted-foreground'}">{places(u.id).length ? names(places(u.id)) : "nowhere yet"}</span>{/snippet}
          <p>{u.text}</p>
          {#snippet action()}{#if may()}<Button size="sm" variant="outline" disabled={!!s.ops[`use-${u.id}`]} href={u.id === "self" && !s.i.self ? "#/storage/docktrine/setup" : `${here}/use-${u.id}`}>{places(u.id).length ? "Change" : "Choose"}</Button>{/if}{/snippet}
        </Setting>
      {/each}
    </div>
  </Section>
</div>

<Drawer open={!!open && item === open.name} title={open?.name ?? ""} subtitle={open ? KIND[open.kind] : ""} onclose={close}>
  {#if open}
    {@const state = destinationState(open)}
    <div class="space-y-8">
      {#if open.state === "failing"}<Alert><strong>{open.message}.</strong> What was sent there can't be restored until it answers.</Alert>{/if}
      <Facts bare>
        <Fact label="State"><p><State level={state.level} text={state.text} note="tested {timeAgo(open.checked_at)}" /></p></Fact>
        <Fact label="Stored"><Fill used={open.bytes} total={open.total} /></Fact>
        <Fact label="Where"><p class="font-mono text-[13px] [overflow-wrap:anywhere]">{where(open)}</p></Fact>
        <Fact label="Used for"><p>{usesOf(open).join(", ") || "nothing yet"}</p></Fact>
      </Facts>
      <Section title="What it can do" level={3}><Supports d={open} /></Section>
      {#if open.unknown}
        <Setting title="{bytes(open.unknown.bytes)} that Docktrine doesn't know">
          <p>{plural(open.unknown.objects, "object")} under its folder that no backup or copy here names. Docktrine never deletes them by itself.</p>
          {#snippet action()}{#if may()}<Button size="sm" variant="outline" onclick={() => unknown(open)}>Delete them</Button>{/if}{/snippet}
        </Setting>
      {/if}
    </div>
  {/if}
  {#snippet actions()}
    {#if open && may()}
      {#if open.kind !== "local" && open.kind !== "cluster"}<Button variant="ghost" class="mr-auto text-destructive" href="{here}/remove-{enc(open.name)}">Remove</Button>{/if}
      <Button variant="outline" disabled={open.state === "checking"} onclick={() => test(open)}>{open.state === "checking" ? "Testing…" : "Test it"}</Button>
      {#if open.kind === "cluster"}<Button href="#/storage/cluster">Go to the cluster</Button>{:else if open.kind !== "local"}<Button href="{here}/edit-{enc(open.name)}">Change</Button>{/if}
    {:else}<Button variant="outline" href={here}>Close</Button>{/if}
  {/snippet}
</Drawer>

<Drawer open={form} title={open ? `Change ${open.name}` : "Add a destination"} subtitle="A place to keep backups and copies" onclose={close}>
  <form id="destination-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); save(); }}>
    {#if !open}
      <Choice legend="What it is" bind:value={kind} options={[
        { id: "s3", label: "Outside S3", text: "Any S3-compatible storage at a provider, or your own elsewhere. Survives losing all of this." },
        { id: "node", label: "A node's disk", text: s.i.nodes.length > 1 ? "Two nodes can keep each other's backups. Lost with that node." : "Takes a second node, which you don't have yet.", disabled: s.i.nodes.length < 2 },
        { id: "cluster", label: "A cluster of your nodes", text: s.i.cluster ? "You have one already." : "Three copies on three nodes or more.", disabled: !!s.i.cluster },
      ]} />
    {/if}
    {#if kind !== "cluster"}
      {#if !open}
        <div>
          <label class="label" for="d-name">Name</label>
          <input id="d-name" class="input font-mono" autocomplete="off" spellcheck="false" placeholder="offsite" aria-invalid={!!nameWrong} bind:value={name} />
          {#if nameWrong}<p class="hint text-destructive">{nameWrong}</p>{/if}
        </div>
      {/if}
      {#if kind === "s3"}<S3Fields bind:f known={!!open} />
      {:else}
        <div class="grid sm:grid-cols-2 gap-4">
          <div><label class="label" for="d-node">Node</label><select id="d-node" class="input" bind:value={node}>{#each s.i.nodes as n}<option>{n}</option>{/each}</select></div>
          <div><label class="label" for="d-path">Directory on it</label><input id="d-path" class="input font-mono" bind:value={path} /></div>
        </div>
      {/if}
      <p class="footnote">Before it's saved, Docktrine writes, reads and deletes a small file there, and tries what else it can do.{#if kind === "s3"}{" "}The key stays on the gateway: nodes never get it.{/if}</p>
      {#if refused}<Alert>{refused} Nothing was saved.</Alert>{/if}
    {/if}
  </form>
  {#snippet actions()}
    <Button variant="outline" href={open ? `${here}/${enc(open.name)}` : here}>Cancel</Button>
    {#if kind === "cluster"}<Button href="#/storage/cluster/new">Go on</Button>
    {:else}<Button type="submit" form="destination-form" disabled={!ready || testing}>{testing ? "Testing…" : "Test and save"}</Button>{/if}
  {/snippet}
</Drawer>

<Drawer open={may() && !!open && !!item?.startsWith("remove-")} title="Remove {open?.name}" subtitle="Docktrine forgets it" onclose={close}>
  {#if open}
    {@const uses = usesOf(open)}
    <div class="space-y-6">
      {#if uses.length}
        <Alert><strong>It's still used for {names(uses.map((u) => u[0].toLowerCase() + u.slice(1)))}.</strong> Send those elsewhere first.</Alert>
      {:else}
        <p class="text-sm">What's stored there stays, {bytes(open.bytes)}, and isn't offered for restoring any more. Added again with the same folder, it's found again.</p>
        <TypeName name={open.name} bind:value={typed} />
      {/if}
    </div>
  {/if}
  {#snippet actions()}
    <Button variant="outline" href="{here}/{enc(open?.name ?? '')}">Cancel</Button>
    {#if open && usesOf(open).length}<Button href={here}>See what goes where</Button>{:else}<Button variant="destructive" disabled={typed !== open?.name} onclick={() => remove(open!)}>Remove it</Button>{/if}
  {/snippet}
</Drawer>

<Drawer open={may() && !!using} title={using?.label ?? ""} subtitle="Where they go" onclose={close}>
  {#if using}
    {@const several = using.id === "backups"}
    {@const options = s.i.destinations.map((d) => ({ id: d.name, label: d.name, text: using.why(d) ? `${using.why(d)}.` : `${KIND[d.kind]}, ${where(d)}`, disabled: !!using.why(d) }))}
    <form id="use-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); use(); }}>
      {#if several}<Several legend="Each backup goes to all of these" bind:value={picked} options={[{ id: OWN, label: "Each app's own node", text: "Quick to restore from, and lost with the node." }, ...options]} />
      {:else}<Choice legend="One of these" bind:value={() => picked[0], (p) => (picked = [p])} {options} />{/if}
      {#if several && picked.length && !picked.some((p) => p !== OWN)}<Alert kind="warning">Then a backup is lost together with what it's a backup of.</Alert>{/if}
      {#if several && !picked.length}<Alert>Backups have to go somewhere.</Alert>{/if}
      {#if !several && changed && s.i.uses[using.id]?.length}
        <Choice legend="What is there already" bind:value={move} options={[
          { id: "move", label: "Move it too", text: "It stays in use meanwhile. Can be stopped, and undone for 7 days." },
          { id: "new", label: "Only send new ones there", text: "What is there stays there, and can be restored from there." },
        ]} />
        {#if move === "move"}<Section title="What happens" level={3}><Steps steps={[
          { text: `Everything is copied to ${picked[0]}` }, { text: "Each object is compared, by size and checksum" },
          { text: "All at once, the new place is used", note: "Until then, stopping it changes nothing." }, { text: `After 7 days it's deleted from ${s.i.uses[using.id]![0]}` },
        ]} /></Section>{/if}
      {/if}
    </form>
  {/if}
  {#snippet actions()}
    <Button variant="outline" href={here}>Cancel</Button>
    <Button type="submit" form="use-form" disabled={!changed || !picked.length}>{using?.id !== "backups" && move === "move" && using && s.i.uses[using.id]?.length ? "Move" : "Save"}</Button>
  {/snippet}
</Drawer>
