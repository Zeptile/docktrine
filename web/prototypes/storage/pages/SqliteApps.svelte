<script lang="ts">
  // Every app whose SQLite files are copied all the time, and what moves and
  // restores left behind
  import Alert from "$lib/components/ui/Alert.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Lines from "$lib/components/ui/Lines.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes, timeAgo } from "$lib/format";
  import { appHref, appOf, plural, s, streamState, worst } from "../store.svelte";
  import KeptTable from "./KeptTable.svelte";

  let apps = $derived(s.i.apps.filter((a) => a.sqlite && !a.destroyed));
  const LINES = "sqlite:\n  files: [/data/app.db]   # paths in the container, in a named volume\n  when_lost: wait         # or: move";
</script>

<div class="space-y-8">
  {#if apps.length}
    <Section title="Apps">
      {#snippet lead()}Changes are sent within seconds while the app runs. If its node is lost, so are the last seconds.{/snippet}
      <Table columns={[{ id: "app", label: "App" }, { id: "state", label: "State", card: "corner" }, { id: "file", label: "Files" }, { id: "sent", label: "Last change sent" }, { id: "lost", label: "If its node is lost" }, { id: "size", label: "Size", align: "right" }]} data-testid="sqlite">
        {#each apps as a (appOf(a))}
          {@const w = worst(a)}{@const state = streamState(w.state)}
          <tr class="group relative">
            <Cell col="app"><a href={appHref(a, "sqlite")} class="font-medium group-hover:text-link after:absolute after:inset-0 [overflow-wrap:anywhere]">{appOf(a)}</a><span class="block text-[12px] font-normal text-muted-foreground [overflow-wrap:anywhere]">on {a.node}</span></Cell>
            <Cell col="state"><State level={a.sqlite!.lost ? "bad" : state.level} text={a.sqlite!.lost ? "node is lost" : state.text} /></Cell>
            <Cell col="file" class="font-mono text-[12px] [overflow-wrap:anywhere]">{a.sqlite!.files[0].path}{#if a.sqlite!.files.length > 1}<span class="block font-sans text-muted-foreground">and {plural(a.sqlite!.files.length - 1, "more file")}</span>{/if}</Cell>
            <Cell col="sent" class="whitespace-nowrap text-muted-foreground">{timeAgo(w.sent_at)}{#if w.waiting}<span class="block text-[12px] text-destructive">{bytes(w.waiting)} waiting</span>{/if}</Cell>
            <Cell col="lost">{a.sqlite!.when_lost === "move" ? "moves by itself" : "waits for you"}</Cell>
            <Cell col="size" class="whitespace-nowrap">{bytes(a.sqlite!.files.reduce((n, f) => n + f.bytes, 0))}</Cell>
          </tr>
        {/each}
      </Table>
    </Section>
  {:else}
    <Empty title="No app copies its SQLite files yet">Name the file in the app's docktrine.yaml, and every change is sent to another place within seconds. The app itself stays as it is.</Empty>
    {#if !s.i.uses.streams}<Alert kind="warning">There is no place for the copies yet. <a href="#/storage/destinations/new" class="text-link hover:underline">Add one</a></Alert>{/if}
  {/if}
  {#if s.i.kept.length}
    <Section title="Left behind">
      {#snippet lead()}When an app moves or is restored, what was there before is kept for 7 days.{/snippet}
      <KeptTable kept={s.i.kept} apps />
    </Section>
  {/if}
  <Section title={apps.length ? "Add another" : "In docktrine.yaml"}><div class="max-w-2xl"><Lines text={LINES} /></div></Section>
</div>
