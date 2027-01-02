<script lang="ts">
  // An environment's backups: where each one is, and restoring one, also on
  // another node
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { confirmAction } from "$lib/confirm";
  import { moment, names } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Archive } from "lucide-svelte";
  import { OWN, type AppData, type Backup } from "../model";
  import { KIND, appHref, appOf, destination, go, may, now, offNode, placeName, run, s, sleep, where } from "../store.svelte";
  import Places from "../ui/Places.svelte";
  import Several from "../ui/Several.svelte";

  let { a, item }: { a: AppData; item?: string } = $props();
  let here = $derived(appHref(a, "backups"));
  const close = () => go(here);
  let busy = $derived(!!s.ops[`app-${appOf(a)}`]);
  let off = $derived(a.places.some((p) => offNode(p, a.node)));
  const reach = (place: string) => !s.i.away.includes(place === OWN ? a.node : (destination(place)?.node ?? "")) && destination(place)?.state !== "failing";
  const level = { ok: "ok", running: "busy", failed: "bad" } as const;
  const copies = (b: Backup) => b.copies.map((c) => ({ name: placeName(c.place, a.node), level: reach(c.place) ? level[c.state] : ("off" as const), note: c.message ?? (reach(c.place) ? undefined : "doesn't answer") }));
  const usable = (b: Backup) => b.copies.filter((c) => c.state === "ok" && reach(c.place));

  async function take() {
    a.backups.unshift({ id: Date.now(), at: now(), why: "by sam", copies: a.places.map((place) => ({ place, state: "running" })) });
    const b = a.backups[0];
    for (const c of b.copies) { await sleep(1300); Object.assign(c, { state: "ok", bytes: a.backups[1]?.copies.find((x) => x.bytes)?.bytes ?? 1e8 }); }
    toast(`${appOf(a)} is backed up`);
  }
  async function remove(b: Backup) {
    if (await confirmAction({ title: "Delete this backup?", message: `From ${moment(b.at)}, in ${names(b.copies.map((c) => placeName(c.place, a.node)))}. It can't be restored after that.`, confirmLabel: "Delete it", danger: true })) a.backups = a.backups.filter((x) => x.id !== b.id);
  }

  // Restoring one
  let picked = $derived(item?.startsWith("restore-") ? a.backups.find((b) => String(b.id) === item.slice(8)) : undefined);
  let from = $state(OWN);
  let to = $state("");
  // Where new ones go
  let places = $state<string[]>([]);
  let daily = $state("");
  let filled = "";
  $effect(() => {
    if (item === filled) return;
    filled = item ?? "";
    if (picked) { from = usable(picked)[0]?.place ?? ""; to = a.destroyed || a.away ? (s.i.nodes.find((n) => n !== a.node && !s.i.away.includes(n)) ?? "") : a.node; }
    places = [...a.places];
    daily = a.daily ?? "";
  });
  function restore() {
    const node = to, moves = node !== a.node;
    close();
    run(`app-${appOf(a)}`, `Restoring ${appOf(a)}${moves ? ` on ${node}` : ""}`, ["Fetch and check", ...(a.away || a.destroyed ? [] : ["Stop the app"]), "Put the files in place", "Start it"], () => {
      if (moves) Object.assign(a, { node, away: false, destroyed: false, places: a.places.length ? a.places : (s.i.uses.backups ?? []) });
      toast(`${appOf(a)} is restored${moves ? ` and runs on ${node}` : ""}`);
    });
  }
</script>

<div class="space-y-8">
  {#if !a.destroyed}
    <div class="space-y-3">
      {#if a.away}<Alert><strong>{a.node} doesn't answer.</strong> Backups that are elsewhere can be restored on another node.</Alert>{/if}
      <Setting title="Backups go to">
        {#snippet badge()}<span class="font-normal text-[13px]">{names(a.places.map((p) => placeName(p, a.node)))}</span>{/snippet}
        <p class={off ? "" : "text-warning"}>{off ? `Still there if ${a.node} is lost.` : `Lost together with ${a.node}.`}</p>
        <p>Before each deploy{a.daily ? `, and every day at ${a.daily}` : ""}.</p>
        {#snippet action()}{#if may()}<Button size="sm" variant="outline" href="{here}/places">Change</Button>{/if}{/snippet}
      </Setting>
    </div>
  {/if}
  <Section title="Backups">
    {#snippet actions()}{#if may() && !a.destroyed}<Button size="sm" disabled={busy || a.away || a.backups[0]?.copies.some((c) => c.state === "running")} onclick={take}><Archive /> Back up now</Button>{/if}{/snippet}
    {#if a.backups.length}
      <Table columns={[{ id: "at", label: "Taken" }, { id: "why", label: "Why", card: "plain" }, { id: "in", label: "Kept in" }, { id: "size", label: "Size", align: "right" }, { id: "do", label: "Actions", quiet: true }]} data-testid="app-backups">
        {#each a.backups as b (b.id)}
          <tr>
            <Cell col="at" class="whitespace-nowrap font-medium">{moment(b.at)}<span class="block text-[12px] font-normal text-muted-foreground">{timeAgo(b.at)}</span></Cell>
            <Cell col="why">{b.why}</Cell>
            <Cell col="in"><Places places={copies(b)} /></Cell>
            <Cell col="size" class="whitespace-nowrap">{b.copies.some((c) => c.bytes) ? bytes(b.copies.find((c) => c.bytes)!.bytes) : ""}</Cell>
            <Cell col="do">{#if may()}<div class="row-actions">
              <Button size="sm" variant="ghost" disabled={busy || !usable(b).length} href={busy || !usable(b).length ? undefined : `${here}/restore-${b.id}`} aria-label="Restore the backup of {moment(b.at)}">Restore</Button>
              <Button size="sm" variant="ghost" onclick={() => remove(b)} aria-label="Delete the backup of {moment(b.at)}">Delete</Button></div>{/if}</Cell>
          </tr>
        {/each}
      </Table>
    {:else}<Empty>None yet. The first is taken before the next deploy.</Empty>{/if}
  </Section>
</div>

<Drawer open={may() && !!picked} title="Restore {appOf(a)}" subtitle={picked ? `To ${moment(picked.at)}, ${picked.why}` : ""} onclose={close}>
  {#if picked}
    {@const moves = to !== a.node}
    <form id="restore-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); restore(); }}>
      <div class="grid sm:grid-cols-2 gap-4">
        <div>
          <label class="label" for="r-from">From</label>
          <select id="r-from" class="input" bind:value={from}>{#each usable(picked) as c}<option value={c.place}>{placeName(c.place, a.node)}</option>{/each}</select>
        </div>
        <div>
          <label class="label" for="r-to">On</label>
          <select id="r-to" class="input" bind:value={to}>{#each s.i.nodes as n}<option value={n} disabled={s.i.away.includes(n)}>{n}{n === a.node ? ", where it ran" : ""}{s.i.away.includes(n) ? ", doesn't answer" : ""}</option>{/each}</select>
        </div>
      </div>
      {#if moves && a.away}<Alert kind="warning">If {a.node} comes back, its copy of {a.app} is stopped first. Its volume is kept for 7 days.</Alert>{/if}
      <Section title="What happens" level={3}><Steps steps={[
        { text: `The backup is fetched from ${placeName(from, a.node)} and checked`, note: "If it's damaged or can't be reached, nothing changes." },
        ...(a.away || a.destroyed ? [] : [{ text: `${a.app} stops, and what it has now is backed up` }]),
        { text: `Its files are put in place on ${to}` }, { text: `${a.app} starts${moves ? ", and traffic goes there" : ""}` },
      ]} /></Section>
      <Section title="Checks" level={3}><Checks checks={[
        { status: "ok", title: "All parts of the backup are there" }, { status: "ok", title: `${to} has room for it` },
        ...(a.sqlite ? [{ status: "info" as const, title: "Its SQLite files have newer versions", detail: "This puts back the ones from the backup. The SQLite tab restores them to any moment." }] : []),
      ]} /></Section>
    </form>
  {/if}
  {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="restore-form" variant={a.away || a.destroyed ? "default" : "destructive"}>{a.away || a.destroyed ? `Restore on ${to}` : `Replace the data of ${a.app}`}</Button>{/snippet}
</Drawer>

<Drawer open={may() && item === "places"} title="Backups of {a.app}" subtitle={a.env} onclose={close}>
  <form id="places-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); a.places = [...places]; a.daily = daily || undefined; toast("Saved"); close(); }}>
    <Several legend="Each backup goes to all of these" bind:value={places} options={[{ id: OWN, label: a.node, text: "The app's own node. Quick to restore from, and lost with it." }, ...s.i.destinations.filter((d) => d.kind !== "local" || a.node !== "gateway").map((d) => ({ id: d.name, label: d.name, text: `${KIND[d.kind]}, ${where(d)}` }))]} />
    {#if places.length && !places.some((p) => offNode(p, a.node))}<Alert kind="warning">If {a.node} is lost, {a.app} is lost with its backups.</Alert>{/if}
    <div>
      <label class="label" for="p-daily">Every day at</label>
      <input id="p-daily" class="input sm:max-w-40" type="time" bind:value={daily} />
      <p class="hint">In your time. Leave it empty for only before deploys.</p>
    </div>
    {#if s.i.destinations.length < 2}<p class="footnote">Other places are added under <a href="#/storage/destinations/new" class="text-link hover:underline">Destinations</a>.</p>{/if}
  </form>
  {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="places-form" disabled={!places.length}>Save</Button>{/snippet}
</Drawer>
