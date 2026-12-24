<script lang="ts">
  // What it can be restored to, where that's kept, and each snapshot
  import { api, ApiError, type DatabaseChange, type DatabaseDetails, type DatabaseSnapshot, type DatabaseSnapshots } from "$lib/api";
  import { localTime, moment, primary, restorable, snapshotWhy, targetState, utcTime } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Archive, History, Plus } from "lucide-svelte";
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
  import Restore from "./Restore.svelte";
  import RestoreRange from "./RestoreRange.svelte";
  import S3Form from "./S3Form.svelte";

  interface Props {
    db: DatabaseDetails;
    base: string;
    item?: string;
    may: boolean;
    mayDestroy: boolean;
    busy: boolean;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
    changed: () => void;
  }
  let { db, base, item, may, mayDestroy, busy, change, changed }: Props = $props();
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
  let s3 = $derived(all?.targets.find((t) => t.kind === "s3"));
  // From one place or another
  let times = $derived(restorable(all?.targets ?? []));
  const iso = (ms: number) => new Date(ms).toISOString();
  const recent = (ms: number) => Date.now() - ms < 3 * 60_000;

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
      {#snippet actions()}{#if may && times.length}<Button size="sm" variant="outline" disabled={busy} href={busy ? undefined : `${here}/restore`}><History /> Restore</Button>{/if}{/snippet}
      {#if all && times.length}
        <div class="riveted px-4 sm:px-6 py-4">
          <p class="text-sm mb-4" data-testid="restorable">
            Any moment from <strong class="font-semibold">{moment(iso(times[0][0]))}</strong> to <strong class="font-semibold">{recent(times[times.length - 1][1]) ? "a minute ago" : moment(iso(times[times.length - 1][1]))}</strong>{#if times.length > 1}, except {times.length === 2 ? "the hole" : `the ${times.length - 1} holes`} where its log is missing{/if}.
          </p>
          <RestoreRange targets={all.targets} snapshots={all.snapshots} />
        </div>
      {:else if place}
        <Empty title="Nothing to restore yet" icon={Archive}>
          {#if place.state === "paused"}Snapshots are paused until there is room. Once the first is taken, you can go back to any minute from then on.
          {:else}The first snapshot is due {moment(place.next_at)}. From then on you can go back to any minute.{#if may}{" "}Take one now to start earlier.{/if}{/if}
        </Empty>
      {/if}
    </Section>

    <Section title="Kept in">
      <div class="space-y-3">
        {#each all.targets as t (t.kind)}
          {@const state = targetState(t)}
          <Setting title={t.kind === "s3" ? "S3" : `On ${node}`} data-testid="target">
            {#snippet badge()}<span class="font-normal text-[13px]"><State level={state.level} text={state.text} /></span>{/snippet}
            {#if t.s3}<p><span class="font-mono break-all">{t.s3.endpoint.replace("https://", "")}/{t.s3.bucket}/{t.s3.path}</span></p>{/if}
            {#if t.unconfirmed}
              <p>Nothing is sent yet: nobody has shown that they saved its encryption key. Go on to get a new one.</p>
            {:else}
            <p>For {t.keep_days} {t.keep_days === 1 ? "day" : "days"}, {t.used_bytes ? bytes(t.used_bytes) : "nothing yet"}{#if t.disk_bytes}, with {bytes(t.disk_free_bytes)} free on the disk{/if}. {t.kind === "s3" ? `Encrypted, and still there if ${node} is lost.` : "Lost with the node."}</p>
            <p>One every day at {localTime(t.daily_at)}, a full one each week.
              {#if t.state === "paused"}None until {t.kind === "s3" ? "it answers and there is room" : "there is room"} again.{:else if t.state === "failing" || t.state === "setup"}None until it works.{:else}The log between them is {t.kind === "s3" ? "sent" : "archived"} every minute{#if t.waiting_bytes}; {bytes(t.waiting_bytes)} of it wait{/if}.{/if}</p>
            {/if}
            {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/{t.kind}">{t.unconfirmed ? "Go on" : "Change"}</Button>{/if}{/snippet}
          </Setting>
        {/each}
        {#if !s3}
          <Setting title="S3" data-testid="no-s3">
            {#snippet badge()}<span class="font-normal text-[13px]"><State level="off" text="not set up" /></span>{/snippet}
            <p>If {node} is lost, its snapshots are lost with it. Any S3-compatible storage keeps a second copy, encrypted before it leaves the node.</p>
            {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/s3"><Plus /> Add S3</Button>{/if}{/snippet}
          </Setting>
        {/if}
      </div>
    </Section>

    {#if all.snapshots.length}
      <Section title="Snapshots">
        <Table columns={[{ id: "at", label: "Taken" }, { id: "why", label: "Why", card: "plain" }, { id: "type", label: "Type", wide: true, card: "hide" }, ...(s3 ? [{ id: "in", label: "Kept in" }] : []), { id: "state", label: "State", card: "corner" }, { id: "size", label: "Size", align: "right" }, ...(may ? [{ id: "do", label: "Actions", quiet: true }] : [])]} data-testid="snapshots">
          {#each rows as s (s.id)}
            <tr>
              <Cell col="at" class="whitespace-nowrap font-medium">{moment(s.started_at)}<span class="block text-[12px] font-normal text-muted-foreground">{timeAgo(s.started_at)}</span></Cell>
              <Cell col="why" class="[overflow-wrap:anywhere]">{snapshotWhy(s)}{#if s.message}<span class="block text-[12px] {s.status === 'cancelled' ? 'text-muted-foreground' : 'text-destructive'}">{s.message}</span>{/if}</Cell>
              <Cell col="type" class="text-muted-foreground">{s.type ?? ""}</Cell>
              {#if s3}<Cell col="in" class="whitespace-nowrap">{s.target === "s3" ? "S3" : "the node"}</Cell>{/if}
              <Cell col="state" class="whitespace-nowrap">
                <State level={s.status === "running" ? "busy" : s.status === "failed" ? "bad" : s.status === "cancelled" ? "off" : s.message ? "warn" : "ok"}
                  text={s.status === "running" ? "being taken" : failed(s) ? s.status : s.message ? "damaged" : "kept"} />
              </Cell>
              <Cell col="size" class="whitespace-nowrap">{s.size_bytes ? bytes(s.size_bytes) : ""}</Cell>
              {#if may}<Cell col="do">{#if s.status === "ok"}<div class="row-actions"><Button size="sm" variant="ghost" disabled={busy} href={busy ? undefined : `${here}/restore-${s.id}`} aria-label="Restore the snapshot of {moment(s.started_at)}">Restore</Button></div>{/if}</Cell>{/if}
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
    <p class="footnote">A full one stays until the next full one is old enough too, so up to a week more is kept. They're on the same disk as the database: quick to restore from, and lost with it.</p>
    {#if refused}<Alert>{refused}</Alert>{/if}
  </form>
  {#snippet actions()}
    <Button variant="outline" href={here}>Cancel</Button>
    <Button type="submit" form="snapshots-form" disabled={sending || !place || !time}>{sending ? "Saving…" : "Save"}</Button>
  {/snippet}
</Drawer>

{#if all}<Restore {db} {all} {item} {here} {may} {mayDestroy} {busy} {change} />{/if}

<S3Form name={db.name} {node} target={s3} open={item === "s3" && may && !!all} {here} onclose={close} changed={(s) => { all = s; changed(); }} />
