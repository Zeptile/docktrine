<script lang="ts">
  // How it has been: size, connections, lag and slow queries over a time
  import TimeChart from "$lib/components/dashboard/TimeChart.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Readout from "$lib/components/ui/Readout.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes } from "$lib/format";
  import { Activity } from "lucide-svelte";
  import { replicas, series, type Db } from "../data";
  import DrawerButtons from "../parts/DrawerButtons.svelte";

  let { db, base, item, may }: { db: Db; base: string; item?: string; may: boolean } = $props();
  let here = $derived(`${base}/monitoring`);
  const GB = 1024 ** 3;
  const ranges = [{ days: 1, label: "24 hours" }, { days: 7, label: "7 days" }, { days: 30, label: "30 days" }];
  let days = $state(7);
  let to = Date.now();
  let from = $derived(to - days * 86_400_000);
  const day = (t: number) => (days === 1 ? new Date(t).toLocaleTimeString("en-GB", { hour: "2-digit", minute: "2-digit" }) : new Date(t).toLocaleDateString("en-GB", { day: "numeric", month: "short" }));
  let xTicks = $derived([{ at: from, label: day(from) }, { at: (from + to) / 2, label: day((from + to) / 2) }, { at: to, label: "Now" }]);

  let measured = $derived(db.connections !== undefined && db.size > GB / 10);
  // A round number above, that halves well
  const nice = (v: number) => [1, 2, 4, 10, 20, 40, 60, 100, 200, 400, 1000].find((n) => n >= v) ?? v;
  let gb = $derived(db.size / GB);
  let grow = $derived((db.grows ?? 0) / GB);
  let size = $derived(series(days, gb - grow * days, gb, 0, gb * 0.002));
  let sizeMax = $derived(nice(gb * 1.15));
  let n = $derived(db.connections ?? 0);
  let conns = $derived(series(days, n * 0.8, n, n * 0.25, n * 0.12));
  let first = $derived(replicas(db).find((r) => r.level === "ok"));
  let slow = $derived(db.queries);
</script>

{#if !measured}
  <Empty title={db.connections === undefined ? "Nothing to measure" : "Not enough yet"} icon={Activity}>
    {db.connections === undefined ? `${db.name}'s primary doesn't answer. What was measured before is shown again when it does.` : "It was created a few minutes ago. The charts begin once there is an hour to show."}
  </Empty>
{:else}
  <div class="riveted px-3 sm:px-4 py-2 grid grid-cols-2 sm:grid-cols-4 sm:divide-x mb-8" data-testid="readouts">
    <Readout id="size" label="Size" value={bytes(db.size)} />
    <Readout id="full" label="Disk full in" value={(db.fullIn ?? 0) > 365 ? "over a year" : `${db.fullIn} days`} tone={(db.fullIn ?? 0) < 30 ? "text-warning" : ""} />
    <Readout id="connections" label="Connections" value={n} of="of {db.maxConnections}" tone={n / db.maxConnections > 0.8 ? "text-warning" : ""} />
    <Readout id="lag" label="Furthest behind" value={!replicas(db).length ? "—" : replicas(db).some((r) => r.level === "bad") ? "5 h" : `${Math.max(...replicas(db).map((r) => r.lagSeconds ?? 0))} s`} tone={replicas(db).some((r) => r.level === "bad") ? "text-destructive" : ""} />
  </div>
  <div class="space-y-8">
    <Section title="Over time">
      {#snippet actions()}
        <div class="flex gap-1 text-[13px]" role="group" aria-label="Time range">
          {#each ranges as r (r.days)}<button class="px-2.5 h-7 rounded-md {days === r.days ? 'brass-fill font-medium' : 'text-muted-foreground hover:text-foreground hover:bg-muted'}" aria-pressed={days === r.days} onclick={() => (days = r.days)}>{r.label}</button>{/each}
        </div>
      {/snippet}
      <div class="riveted px-4 sm:px-6 py-4 grid lg:grid-cols-2 gap-x-10 gap-y-6">
        <div>
          <h3 class="text-sm font-semibold mb-2">Size <span class="font-normal text-muted-foreground">grows {bytes(grow * GB)} a day</span></h3>
          <TimeChart height={130} {from} {to} yMax={sizeMax} yTicks={[0, sizeMax / 2, sizeMax]} unit={(v) => (v ? `${v} GiB` : "0")} {xTicks} areas={[{ top: size, cls: "text-muted-foreground", opacity: 0.18, stroke: true }]} label="Size over {days} days, now {bytes(db.size)}" />
        </div>
        <div>
          <h3 class="text-sm font-semibold mb-2">Connections <span class="font-normal text-muted-foreground">at most {db.maxConnections}</span></h3>
          <TimeChart height={130} {from} {to} yMax={nice(n * 1.4)} yTicks={[0, nice(n * 1.4) / 2, nice(n * 1.4)]} {xTicks} areas={[{ top: conns, cls: "text-muted-foreground", opacity: 0.18, stroke: true }]} label="Connections over {days} days, now {n}" />
        </div>
        {#if first}
          <div class="lg:col-span-2">
            <h3 class="text-sm font-semibold mb-2">Behind the primary <span class="font-normal text-muted-foreground">in seconds, by replica</span></h3>
            <TimeChart height={110} {from} {to} yMax={4} yTicks={[0, 2, 4]} unit={(v) => (v ? `${v} s` : "0")} {xTicks}
              lines={replicas(db).filter((r) => r.level === "ok").map((r, i) => ({ points: series(days, 0.2 + i * 0.7, r.lagSeconds ?? 0, 0.15 + i * 0.3, 0.3 + i * 0.4), label: r.node, cls: i ? "text-brass" : "text-muted-foreground", strong: !!i }))} label="Lag of each replica" />
          </div>
        {/if}
      </div>
    </Section>

    <Section title="Slowest queries">
      {#snippet lead()}By the time they took together, over the last {ranges.find((r) => r.days === days)?.label}. Values are left out.{/snippet}
      {#if slow.length}
        <Table columns={[{ id: "q", label: "Query" }, { id: "db", label: "Database", wide: true }, { id: "calls", label: "Calls", align: "right" }, { id: "mean", label: "Average", align: "right" }, { id: "share", label: "Of all time", align: "right" }]} data-testid="queries">
          {#each slow as q (q.text)}
            <tr>
              <Cell col="q" class="font-mono text-[12px]"><span class="line-clamp-2 max-w-2xl break-words" title={q.text}>{q.text}</span></Cell>
              <Cell col="db" class="font-mono">{q.database}</Cell>
              <Cell col="calls">{q.calls.toLocaleString("en")}</Cell>
              <Cell col="mean" class="whitespace-nowrap">{q.mean} ms</Cell>
              <Cell col="share">{q.share}%</Cell>
            </tr>
          {/each}
        </Table>
      {:else}<Empty>No query took long.</Empty>{/if}
    </Section>

    <Setting title="Alerts">
      When a snapshot is late, a replica is over 5 minutes behind, the disk is full within 14 days, or 80% of connections are taken. Sent to your <a class="text-link hover:underline" href="#/alerts">alert channels</a>.
      {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/alerts">Change</Button>{/if}{/snippet}
    </Setting>
  </div>
{/if}

<Drawer open={item === "alerts"} title="Alerts" subtitle={db.name} onclose={() => (location.hash = here)}>
  <div class="space-y-5">
    <div><label class="label" for="a1">Disk full within, in days</label><input id="a1" class="input" type="number" value="14" /></div>
    <div><label class="label" for="a2">A replica is behind for, in minutes</label><input id="a2" class="input" type="number" value="5" /></div>
    <div><label class="label" for="a3">Connections taken, in percent</label><input id="a3" class="input" type="number" value="80" /></div>
    <p class="text-[13px] text-muted-foreground border-t pt-4">A failed or late snapshot, a lost primary and an old primary that isn't confirmed stopped always alert.</p>
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} label="Save" says="Saved" />{/snippet}
</Drawer>
