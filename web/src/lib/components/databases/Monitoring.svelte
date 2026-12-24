<script lang="ts">
  // How it has been: size, connections, lag and slow queries over a time
  import { api, ApiError, type DatabaseDetails, type DatabaseMonitoring, type Point } from "$lib/api";
  import { axis, fullIn, lag, primary, replicas, SIZES, statusOf, TIMES } from "$lib/databases";
  import { bytes } from "$lib/format";
  import { canEverywhere } from "$lib/session";
  import { Activity } from "lucide-svelte";
  import TimeChart from "../dashboard/TimeChart.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Loading from "../ui/Loading.svelte";
  import Readout from "../ui/Readout.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import Table from "../ui/Table.svelte";
  import AlertsForm from "./AlertsForm.svelte";

  interface Props {
    db: DatabaseDetails;
    base: string;
    item?: string;
    may: boolean;
    changed: () => void;
  }
  let { db, base, item, may, changed }: Props = $props();
  let here = $derived(`${base}/monitoring`);

  const ranges = [{ days: 1, label: "24 hours" }, { days: 7, label: "7 days" }, { days: 30, label: "30 days" }];
  let days = $state(7);
  let m = $state<DatabaseMonitoring | null>(null);
  let error = $state<string | null>(null);
  // Again when the page has heard of a newer measurement
  let measured = $derived(db.monitoring.measured_at);
  let name = $derived(db.name);
  $effect(() => {
    void measured;
    let stale = false;
    api.databases.monitoring(name, days).then(
      (r) => { if (!stale) { m = r; error = null; } },
      (e) => { if (!stale) error = e instanceof ApiError ? e.message : "the server didn't answer"; }
    );
    return () => { stale = true; };
  });

  let node = $derived(primary(db)?.server ?? "its node");
  let health = $derived(statusOf(db)?.health);
  let soon = $derived(db.monitoring);
  let left = $derived(fullIn(soon));
  let copies = $derived(replicas(db));
  // Those that have one; the others are being copied
  let behind = $derived(copies.filter((r) => r.lag_at && !["copying", "outdated"].includes(r.state ?? "")).map((r) => r.lag_seconds ?? 0));
  let furthest = $derived(Math.max(...behind));

  // The answer's own time, which is a moment old
  let from = $derived(m ? new Date(m.from).getTime() : 0);
  let to = $derived(m ? new Date(m.to).getTime() : 0);
  const day = (t: number) =>
    to - from < 2 * 86_400_000
      ? new Date(t).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", hour12: false })
      : new Date(t).toLocaleDateString(undefined, { day: "numeric", month: "short" });
  let xTicks = $derived([{ at: from, label: day(from) }, { at: (from + to) / 2, label: day((from + to) / 2) }, { at: to, label: "Now" }]);

  const highest = (list: Point[]) => Math.max(0, ...list.map((p) => p.value));
  let size = $derived(axis(highest(m?.size ?? []), SIZES));
  let last = $derived(m?.size.length ? m.size[m.size.length - 1].value : 0);
  let connections = $derived(axis(highest(m?.connections ?? [])));
  let lags = $derived((m?.lag ?? []).filter((l) => l.points.length > 1));
  let seconds = $derived(axis(Math.max(0, ...lags.map((l) => highest(l.points))), TIMES));
  const shades = ["text-muted-foreground", "text-brass", "text-foreground", "text-link"];
  let over = $derived(ranges.find((r) => r.days === days)!.label);

  const mean = (ms: number) => (ms < 0.1 ? "<0.1 ms" : `${ms < 10 ? ms.toFixed(1) : Math.round(ms).toLocaleString("en")} ms`);
  const share = (p: number) => (p < 1 ? "<1%" : `${Math.round(p)}%`);
  const some = (n: number, what: string) => `${n} ${what}${n === 1 ? "" : "s"}`;
</script>

{#if error}<Alert class="mb-6">Couldn't load how it was: {error}</Alert>{/if}
{#if !m}
  {#if !error}<Loading />{/if}
{:else}
  <div class="space-y-8">
    {#if !measured && !m.size.length}
      <Empty title="Nothing measured yet" icon={Activity}>
        {db.state === "running" ? `${db.name} is measured every minute while it answers. The charts begin after a few of them.` : `${db.name} is only measured while it runs.`}
      </Empty>
    {:else}
      <div class="riveted px-3 sm:px-4 py-2 grid grid-cols-2 sm:grid-cols-4 sm:divide-x" data-testid="readouts">
        <Readout id="size" label="Size" value={bytes(health?.size_bytes ?? last)} />
        <Readout id="full" label="Disk full in" value={left !== undefined ? (left < 1 ? "hours" : some(left, "day")) : soon.disk_grows_bytes !== undefined ? "over a year" : "—"}
          of={soon.disk_grows_bytes === undefined ? "known after a day" : ""} tone={soon.disk_soon ? (left! <= 3 ? "text-destructive" : "text-warning") : ""} />
        <Readout id="connections" label="Connections" value={health?.connections ?? "—"} of={health ? `of ${health.max_connections}` : ""} tone={soon.connections_high ? "text-warning" : ""} />
        <Readout id="lag" label="Furthest behind" value={behind.length ? lag(furthest) : "—"} of={copies.length ? "" : "no replicas"} tone={furthest > soon.alerts.lag_minutes * 60 ? "text-warning" : ""} />
      </div>

      <Section title="Over time">
        {#snippet actions()}
          <div class="flex gap-1 text-[13px]" role="group" aria-label="Time range">
            {#each ranges as r (r.days)}<button class="px-2.5 h-7 rounded-md {days === r.days ? 'brass-fill font-medium' : 'text-muted-foreground hover:text-foreground hover:bg-muted'}" aria-pressed={days === r.days} onclick={() => (days = r.days)}>{r.label}</button>{/each}
          </div>
        {/snippet}
        {#if m.size.length < 2}
          <Empty>{m.size.length ? "The charts begin in a few minutes." : `Nothing was measured in the last ${over}.`}</Empty>
        {:else}
          <div class="riveted px-4 sm:px-6 py-4 grid grid-cols-1 lg:grid-cols-2 gap-x-10 gap-y-6" data-testid="charts">
            <div>
              <h3 class="text-sm font-semibold mb-2">Size {#if (soon.grows_bytes ?? 0) >= 2 ** 20}<span class="font-normal text-muted-foreground">grows {bytes(soon.grows_bytes)} a day</span>{/if}</h3>
              <TimeChart height={130} {from} {to} yMax={size.max} yTicks={size.ticks} unit={size.unit} {xTicks} areas={[{ top: m.size, cls: "text-muted-foreground", opacity: 0.18, stroke: true }]} label="Size over {over}, now {bytes(last)}" />
            </div>
            <div>
              <h3 class="text-sm font-semibold mb-2">Connections {#if health}<span class="font-normal text-muted-foreground">at most {health.max_connections}</span>{/if}</h3>
              <TimeChart height={130} {from} {to} yMax={connections.max} yTicks={connections.ticks} unit={connections.unit} {xTicks} areas={[{ top: m.connections, cls: "text-muted-foreground", opacity: 0.18, stroke: true }]} label="Connections over {over}, {highest(m.connections)} at most" />
            </div>
            {#if lags.length}
              <div class="lg:col-span-2">
                <h3 class="text-sm font-semibold mb-2">Behind the primary <span class="font-normal text-muted-foreground">by replica</span></h3>
                <TimeChart height={110} {from} {to} yMax={seconds.max} yTicks={seconds.ticks} unit={seconds.unit} {xTicks}
                  lines={lags.map((l, i) => ({ points: l.points, label: l.node, cls: shades[i % shades.length], strong: i % 2 === 1 }))} label="How far each replica was behind over {over}: {lags.map((l) => `${l.node} ${lag(highest(l.points))} at most`).join(', ')}" />
              </div>
            {/if}
          </div>
          {#if soon.disk_free_bytes !== undefined}
            <p class="hint">{bytes(soon.disk_free_bytes)} of {bytes(soon.disk_bytes)} are free on {node}'s disk{#if (soon.disk_grows_bytes ?? 0) >= 2 ** 20}, and everything on it together takes {bytes(soon.disk_grows_bytes)} more a day{/if}.</p>
          {/if}
        {/if}
      </Section>

      <Section title="Slowest queries">
        {#snippet lead()}By the time they took together, over the last {over}. Values are left out.{/snippet}
        {#if m.queries.length}
          <Table columns={[{ id: "q", label: "Query" }, { id: "db", label: "Database", wide: true }, { id: "calls", label: "Calls", align: "right" }, { id: "mean", label: "Average", align: "right" }, { id: "share", label: "Of all time", align: "right" }]} data-testid="queries">
            {#each m.queries as q}
              <tr>
                <Cell col="q" class="font-mono text-[12px]"><span class="line-clamp-2 max-w-2xl break-words" title={q.text}>{q.text}</span></Cell>
                <Cell col="db" class="font-mono">{q.database}</Cell>
                <Cell col="calls">{q.calls.toLocaleString("en")}</Cell>
                <Cell col="mean" class="whitespace-nowrap">{mean(q.ms / Math.max(1, q.calls))}</Cell>
                <Cell col="share">{share(q.share)}</Cell>
              </tr>
            {/each}
          </Table>
        {:else}<Empty>No query took long.</Empty>{/if}
      </Section>
    {/if}

    <Setting title="Alerts" data-testid="alerts">
      When it doesn't answer, a snapshot fails or is late, a replica is over {some(soon.alerts.lag_minutes, "minute")} behind, the disk is full within {some(soon.alerts.disk_days, "day")}, or {soon.alerts.connections_percent}% of connections are taken. Sent to your {#if $canEverywhere("alerts.manage")}<a class="text-link hover:underline" href="#/alerts">alert channels</a>{:else}alert channels{/if}.
      {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/alerts">Change</Button>{/if}{/snippet}
    </Setting>
  </div>
{/if}

<AlertsForm {db} open={item === "alerts" && may} {here} {changed} />
