<script lang="ts">
  // What it can be restored to, where that's kept, and each snapshot
  import { api, ApiError, type DatabaseDetails, type DatabaseSnapshot, type DatabaseSnapshots } from "$lib/api";
  import { localTime, moment, primary, snapshotWhy, targetState, utcTime } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Archive } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Empty from "../ui/Empty.svelte";
  import Loading from "../ui/Loading.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import State from "../ui/State.svelte";
  import Table from "../ui/Table.svelte";
  import RestoreRange from "./RestoreRange.svelte";

  let { db, base, item, may }: { db: DatabaseDetails; base: string; item?: string; may: boolean } = $props();
  let here = $derived(`${base}/snapshots`);
  const close = () => (location.hash = here);

  // Again each time the page has asked how the database is
  let all = $state<DatabaseSnapshots | null>(null);
  let error = $state<string | null>(null);
  $effect(() => {
    let stale = false;
    api.databases.snapshots(db.name).then(
      (s) => { if (!stale) { all = s; error = null; } },
      (e) => { if (!stale) error = e instanceof ApiError ? e.message : "the server didn't answer"; }
    );
    return () => (stale = true);
  });

  let node = $derived(primary(db)?.server ?? "its node");
  let place = $derived(all?.targets.find((t) => t.kind === "node"));
  // The hole in the newest state is no hole yet: "to" says it
  let gaps = $derived(place?.gaps ?? []);
  const recent = (iso: string) => Date.now() - new Date(iso).getTime() < 3 * 60_000;

  // A month of them is long: the newest first
  const FIRST = 8;
  let older = $state(false);
  let rows = $derived(older ? (all?.snapshots ?? []) : (all?.snapshots ?? []).slice(0, FIRST));
  const failed = (s: DatabaseSnapshot) => s.status === "failed" || s.status === "cancelled";

  // The drawer
  let editing = $derived(item === "node" && may);
  let keep = $state(7);
  let time = $state("03:00");
  let sending = $state(false);
  let refused = $state("");
  let filled = false;
  $effect(() => {
    if (!editing) filled = false;
    else if (place && !filled) {
      filled = true;
      [keep, time, refused] = [place.keep_days, localTime(place.daily_at), ""];
    }
  });
  let days = $derived([...new Set([7, 14, 30, 90, place?.keep_days ?? 7])].sort((a, b) => a - b));

  async function save() {
    if (sending || !place || !time) return;
    sending = true;
    refused = "";
    try {
      all = await api.databases.setSnapshots(db.name, { keep_days: keep, daily_at: utcTime(time) });
      toast(`Snapshots of ${db.name} are taken at ${time} and kept for ${keep} ${keep === 1 ? "day" : "days"}`);
      close();
    } catch (e) {
      refused = e instanceof ApiError ? e.message : "Couldn't save it: the server didn't answer";
    }
    sending = false;
  }
</script>

{#if error}<Alert class="mb-6">Couldn't load the snapshots: {error}</Alert>{/if}
{#if !all}
  {#if !error}<Loading />{/if}
{:else}
  <div class="space-y-8">
    <Section title="Can be restored to">
      {#if place?.from && place.to}
        <div class="riveted px-4 sm:px-6 py-4">
          <p class="text-sm mb-4" data-testid="restorable">
            Any moment from <strong class="font-semibold">{moment(place.from)}</strong> to <strong class="font-semibold">{recent(place.to) ? "a minute ago" : moment(place.to)}</strong>{#if gaps.length}, except {gaps.length === 1 ? "the hole" : `the ${gaps.length} holes`} where its log is missing{/if}.
          </p>
          <RestoreRange targets={all.targets} snapshots={all.snapshots} />
        </div>
      {:else if place}
        <Empty title="Nothing to restore yet" icon={Archive}>
          The first snapshot is due {moment(place.next_at)}. From then on you can go back to any minute.{#if may}{" "}Take one now to start earlier.{/if}
        </Empty>
      {/if}
    </Section>

    <Section title="Kept in">
      <div class="space-y-3">
        {#each all.targets as t (t.kind)}
          {@const state = targetState(t)}
          <Setting title="On {node}" data-testid="target">
            {#snippet badge()}<span class="font-normal text-[13px]"><State level={state.level} text={state.text} /></span>{/snippet}
            <p>For {t.keep_days} {t.keep_days === 1 ? "day" : "days"}, {t.used_bytes ? bytes(t.used_bytes) : "nothing yet"}{#if t.disk_bytes}, with {bytes(t.disk_free_bytes)} free on the disk{/if}. Lost with the node.</p>
            <p>One every day at {localTime(t.daily_at)}, a full one each week.
              {#if t.state === "paused"}None until there is room again.{:else}The log between them is archived every minute{#if t.waiting_bytes}; {bytes(t.waiting_bytes)} of it wait{/if}.{/if}</p>
            {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/{t.kind}">Change</Button>{/if}{/snippet}
          </Setting>
        {/each}
      </div>
    </Section>

    {#if all.snapshots.length}
      <Section title="Snapshots">
        <Table columns={[{ id: "at", label: "Taken" }, { id: "why", label: "Why", card: "plain" }, { id: "type", label: "Type", wide: true, card: "hide" }, { id: "state", label: "State", card: "corner" }, { id: "size", label: "Size", align: "right" }]} data-testid="snapshots">
          {#each rows as s (s.id)}
            <tr>
              <Cell col="at" class="whitespace-nowrap font-medium">{moment(s.started_at)}<span class="block text-[12px] font-normal text-muted-foreground">{timeAgo(s.started_at)}</span></Cell>
              <Cell col="why" class="[overflow-wrap:anywhere]">{snapshotWhy(s)}{#if s.message}<span class="block text-[12px] {s.status === 'cancelled' ? 'text-muted-foreground' : 'text-destructive'}">{s.message}</span>{/if}</Cell>
              <Cell col="type" class="text-muted-foreground">{s.type ?? ""}</Cell>
              <Cell col="state" class="whitespace-nowrap">
                <State level={s.status === "running" ? "busy" : s.status === "failed" ? "bad" : s.status === "cancelled" ? "off" : s.message ? "warn" : "ok"}
                  text={s.status === "running" ? "being taken" : failed(s) ? s.status : s.message ? "damaged" : "kept"} />
              </Cell>
              <Cell col="size" class="whitespace-nowrap">{s.size_bytes ? bytes(s.size_bytes) : ""}</Cell>
            </tr>
          {/each}
        </Table>
        {#if rows.length < all.snapshots.length}<div class="mt-3 text-center"><Button size="sm" variant="ghost" onclick={() => (older = true)}>Show {all.snapshots.length - rows.length} older</Button></div>{/if}
        <p class="hint">An incremental one has only what changed since the one before. From a terminal: <code>docktrine db snapshots {db.name}</code></p>
      </Section>
    {/if}
  </div>
{/if}

<Drawer open={editing} title="Snapshots on the node" subtitle={db.name} onclose={close}>
  <form id="snapshots-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); save(); }}>
    <div class="grid sm:grid-cols-2 gap-4">
      <div>
        <label class="label" for="keep">Keep for</label>
        <select id="keep" class="input" bind:value={keep}>{#each days as d}<option value={d}>{d} {d === 1 ? "day" : "days"}</option>{/each}</select>
      </div>
      <div>
        <label class="label" for="time">Every day at</label>
        <input id="time" class="input" type="time" required bind:value={time} />
        <p class="hint">In your time.</p>
      </div>
    </div>
    {#if place && keep < place.keep_days}<Alert kind="warning">What is older than {keep} {keep === 1 ? "day" : "days"} is deleted after the next snapshot. It can't be restored then.</Alert>{/if}
    {#if refused}<Alert>{refused}</Alert>{/if}
    <p class="text-[13px] text-muted-foreground border-t pt-4">A full one stays until the next full one is old enough too, so up to a week more is kept. They're on the same disk as the database: quick to restore from, and lost with it.</p>
  </form>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" href={here}>Cancel</Button>
      <Button type="submit" form="snapshots-form" disabled={sending || !place || !time}>Save</Button>
    </div>
  {/snippet}
</Drawer>
