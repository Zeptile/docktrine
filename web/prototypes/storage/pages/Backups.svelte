<script lang="ts">
  // Every environment's backups: where they are, and how old the newest is
  // that can be restored. Each has its own on the app's page
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import SearchBox from "$lib/components/ui/SearchBox.svelte";
  import Segments from "$lib/components/ui/Segments.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { names } from "$lib/databases";
  import { timeAgo } from "$lib/format";
  import { Archive } from "lucide-svelte";
  import { OWN } from "../model";
  import { appHref, appOf, backupState, may, newest, newestAway, placeName, s } from "../store.svelte";
  import Fill from "../ui/Fill.svelte";
  import Places from "../ui/Places.svelte";

  let query = $state("");
  let show = $state<"all" | "risk">("all");
  const rank = { bad: 0, warn: 1, busy: 2, ok: 3, off: 4 };
  let rows = $derived(s.i.apps.map((a) => ({ a, state: backupState(a) })).sort((x, y) => rank[x.state.level] - rank[y.state.level]));
  let shown = $derived(rows.filter((r) => appOf(r.a).includes(query.trim().toLowerCase()) && (show === "all" || r.state.level === "bad" || r.state.level === "warn")));
  let places = $derived(s.i.uses.backups ?? []);
  // Where an app has any, and whether its newest one got there
  const kept = (a: (typeof rows)[number]["a"]) => {
    const all = [...new Set([...a.places, ...a.backups.flatMap((b) => b.copies.map((c) => c.place))])];
    return all.map((p) => {
      const last = a.backups.flatMap((b) => b.copies).find((c) => c.place === p);
      const gone = s.i.away.includes(p === OWN ? a.node : (s.i.destinations.find((d) => d.name === p)?.node ?? ""));
      return { name: placeName(p, a.node), level: gone ? ("off" as const) : last?.state === "failed" ? ("bad" as const) : last?.state === "running" ? ("busy" as const) : ("ok" as const), note: gone ? "doesn't answer" : undefined };
    });
  };
</script>

<Setting title="New backups go to" class="mb-6">
  {#snippet badge()}<span class="font-normal text-[13px]">{names(places.map((p) => (p === OWN ? "each app's own node" : p)))}</span>{/snippet}
  <p>{places.some((p) => p !== OWN) ? "An app can say otherwise." : "If a node is lost, its apps are lost with their backups. Send them somewhere else too."}</p>
  {#snippet action()}{#if may()}<Button size="sm" variant={places.some((p) => p !== OWN) ? "outline" : "default"} href="#/storage/destinations/{s.i.destinations.length > 1 ? 'use-backups' : 'new'}">{places.some((p) => p !== OWN) ? "Change" : "Add a place"}</Button>{/if}{/snippet}
</Setting>

{#if !s.i.apps.length}
  <Empty title="No backups yet" icon={Archive}>An app with a volume is backed up before each deploy, and daily if you want.</Empty>
{:else}
  <div class="flex flex-wrap items-center gap-3 mb-4">
    <SearchBox bind:value={query} label="Search apps" />
    <Segments label="Show" bind:value={show} options={[{ id: "all", label: "All" }, { id: "risk", label: "At risk" }]} />
  </div>
  {#if shown.length}
    <Table columns={[{ id: "app", label: "App" }, { id: "state", label: "State", card: "corner" }, { id: "newest", label: "Newest" }, { id: "away", label: "Off its node" }, { id: "in", label: "Kept in" }, { id: "size", label: "Size", align: "right", wide: true }]} data-testid="backups">
      {#each shown as { a, state } (appOf(a))}
        {@const last = newest(a)}{@const away = newestAway(a)}
        <tr class="group relative">
          <Cell col="app"><a href={appHref(a, "backups")} class="font-medium group-hover:text-link after:absolute after:inset-0 [overflow-wrap:anywhere]">{appOf(a)}</a><span class="block text-[12px] font-normal text-muted-foreground [overflow-wrap:anywhere]">{a.destroyed ? "was on" : "on"} {a.node}</span></Cell>
          <Cell col="state"><State level={state.level} text={state.text} /></Cell>
          <Cell col="newest" class="whitespace-nowrap text-muted-foreground">{last ? timeAgo(last.at) : "none"}</Cell>
          <Cell col="away" class="whitespace-nowrap {away ? 'text-muted-foreground' : 'text-warning'}">{away ? timeAgo(away.at) : "none"}</Cell>
          <Cell col="in"><Places places={kept(a)} /></Cell>
          <Cell col="size" class="whitespace-nowrap">{#if last}<Fill used={last.copies.find((c) => c.bytes)?.bytes ?? 0} />{/if}</Cell>
        </tr>
      {/each}
    </Table>
  {:else}<Empty>{query ? "No app is called that." : "No app is at risk."}</Empty>{/if}
  <p class="hint">PostgreSQL databases have snapshots of their own, under <a href="#/databases" class="text-link hover:underline">Databases</a>.</p>
{/if}
