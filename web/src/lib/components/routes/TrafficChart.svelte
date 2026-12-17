<script lang="ts">
  // A route's traffic over time: requests (connections for tcp and udp)
  // with 5xx errors, and latency for HTTP. Gaps are times nobody measured.
  import { api, ApiError, type LBRoute, type TrafficHistory, type Point } from "$lib/api";
  import TimeChart from "../dashboard/TimeChart.svelte";
  import Loading from "../ui/Loading.svelte";
  import { count, ms } from "./util";

  let { route }: { route: LBRoute } = $props();

  const ranges = [
    { hours: 1, label: "1 h" },
    { hours: 24, label: "24 h" },
    { hours: 168, label: "7 days" },
    { hours: 720, label: "30 days" },
  ];
  let hours = $state(24);
  let data = $state<TrafficHistory | null>(null);
  let error = $state<string | null>(null);
  let http = $derived(route.kind === "http");
  let noun = $derived(http ? "requests" : route.kind === "udp" ? "sessions" : "connections");

  $effect(() => {
    const h = hours;
    error = null;
    api.routes
      .traffic(route.id, h)
      .then((d) => (data = d))
      .catch((e) => (error = e instanceof ApiError ? e.message : "Couldn't load the traffic"));
  });

  // 1, 2 or 5 times a power of ten, at least v
  function nice(v: number) {
    if (v <= 0) return 1;
    const p = 10 ** Math.floor(Math.log10(v));
    return [1, 2, 5, 10].map((m) => m * p).find((x) => x >= v)!;
  }

  let from = $derived(data ? new Date(data.since).getTime() : Date.now() - hours * 3600_000);
  // Now as of the answer, not as of the first render
  let to = $derived(data ? Math.max(Date.now(), from) : Date.now());

  // Each step's value in the middle of the step, kept inside the chart: on a
  // route minutes old, the steps around its start and now overhang both ends
  let step = $derived((data?.step_seconds ?? 300) * 1000);
  let mid = $derived((at: string) => new Date(Math.min(to, Math.max(from, new Date(at).getTime() + step / 2))).toISOString());
  let series = $derived.by(() => {
    const pts = data?.points ?? [];
    const pick = (f: (p: (typeof pts)[0]) => number | null): Point[] => pts.flatMap((p) => (f(p) === null ? [] : [{ at: mid(p.at), value: f(p)! }]));
    return {
      requests: pick((p) => (http ? p.requests : p.connections)),
      errors: pick((p) => p.errors_5xx),
      p95: pick((p) => p.p95_ms),
      p50: pick((p) => p.p50_ms),
    };
  });
  let tick = $derived((t: number) =>
    hours <= 24
      ? new Date(t).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit" })
      : new Date(t).toLocaleDateString(undefined, { month: "short", day: "numeric" })
  );
  let xTicks = $derived([
    { at: from, label: tick(from) },
    { at: (from + to) / 2, label: tick((from + to) / 2) },
    { at: to, label: "Now" },
  ]);
  let reqMax = $derived(nice(Math.max(0, ...series.requests.map((p) => p.value))));
  let latMax = $derived(nice(Math.max(0, ...series.p95.map((p) => p.value))));
  let total = $derived(http ? data?.total.requests : data?.total.connections);
  let perStep = $derived(data?.step_seconds === 300 ? "5 minutes" : data?.step_seconds === 3600 ? "hour" : "4 hours");
</script>

<section class="mt-8" aria-labelledby="traffic-title" data-testid="route-traffic-chart">
  <div class="flex flex-wrap items-baseline justify-between gap-3 mb-3">
    <h2 class="section-title" id="traffic-title">Traffic</h2>
    <div class="flex gap-1 text-[13px]" role="group" aria-label="Time range">
      {#each ranges as r}
        <button class="px-2.5 h-7 rounded-md {hours === r.hours ? 'brass-fill font-medium' : 'text-muted-foreground hover:text-foreground hover:bg-muted'}" aria-pressed={hours === r.hours} onclick={() => (hours = r.hours)}>{r.label}</button>
      {/each}
    </div>
  </div>
  <div class="riveted px-4 sm:px-6 py-4">
    {#if error}
      <p class="text-sm text-destructive">{error}</p>
    {:else if !data}
      <Loading />
    {:else if data.points.length === 0}
      <p class="text-sm text-muted-foreground py-6 text-center">Nothing was measured in this time: the load balancer wasn't on, or the route is newer.</p>
    {:else}
      <p class="text-sm mb-2">
        <strong class="tabular-nums">{count(total)}</strong> {noun}
        {#if http && data.total.requests}
          · <span class={data.total.errors_5xx ? "text-destructive" : "text-muted-foreground"}>{count(data.total.errors_5xx)} 5xx</span>
          · <span class="text-muted-foreground">{count(data.total.errors_4xx)} 4xx</span>
          · <span class="text-muted-foreground">p50 {ms(data.total.p50_ms)}, p95 {ms(data.total.p95_ms)}</span>
        {/if}
        <span class="text-muted-foreground">· per {perStep}</span>
      </p>
      <TimeChart
        height={140} {from} {to} yMax={reqMax} yTicks={[0, reqMax / 2, reqMax]} unit={(v) => count(v)} {xTicks}
        areas={[
          { top: series.requests, cls: "text-muted-foreground", opacity: 0.18, stroke: true },
          ...(http ? [{ top: series.errors, cls: "text-destructive", opacity: 0.35, stroke: true }] : []),
        ]}
        lines={http && series.errors.some((p) => p.value > 0) ? [{ points: series.errors.slice(-1), label: "5xx", cls: "text-destructive" }] : []}
        label="{count(total)} {noun} over the last {ranges.find((r) => r.hours === hours)?.label}, per {perStep}{http ? `, ${count(data.total.errors_5xx)} of them 5xx errors` : ''}."
      />
      {#if http && series.p95.length}
        <p class="text-[12px] text-muted-foreground mt-4 mb-1">Time to first byte</p>
        <TimeChart
          height={90} {from} {to} yMax={latMax} yTicks={[0, latMax]} unit={(v) => (v ? `${v} ms` : "0")} {xTicks}
          lines={[
            { points: series.p50, label: "p50", cls: "text-muted-foreground" },
            { points: series.p95, label: "p95", cls: "text-brass", strong: true },
          ]}
          label="Latency over the same time: p50 {ms(data.total.p50_ms)}, p95 {ms(data.total.p95_ms)}."
        />
      {/if}
    {/if}
  </div>
</section>
