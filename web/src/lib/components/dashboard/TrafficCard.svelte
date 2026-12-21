<script lang="ts">
  // Every HTTP route's last 24 hours together, and the busiest routes
  import type { DashboardLB } from "$lib/api";
  import { count, ms } from "../routes/util";

  let { lb }: { lb: DashboardLB } = $props();

  let t = $derived(lb.traffic);
  let total = $derived(t.total.requests);
  let errors = $derived(t.total.errors_5xx ?? 0);
  let max = $derived(Math.max(1, ...t.hours.map((h) => h.requests ?? 0)));
  let top = $derived(t.hours.reduce((a, b) => ((b.requests ?? 0) > (a.requests ?? 0) ? b : a), t.hours[0]));
  let busiestMax = $derived(Math.max(1, ...t.busiest.map((r) => r.requests)));
  // Blocked requests are among the requests (answered 403 or 413); older
  // APIs don't send them
  let blocked = $derived(t.blocked_total ?? 0);
  const blockedAt = (i: number) => t.blocked?.[i] ?? 0;
  const H = 110;

  const hour = (iso: string) => new Date(iso).toLocaleTimeString(undefined, { hour: "2-digit", minute: "2-digit", hour12: false });
  function rate(errs: number, requests: number) {
    if (!errs || !requests) return "0%";
    const p = (errs * 100) / requests;
    return p < 0.1 ? "<0.1%" : `${p < 10 ? p.toFixed(1) : Math.round(p)}%`;
  }
  // The same rule as "Needs attention": 5 errors and 5%
  const many = (errs: number, requests: number) => errs >= 5 && errs >= requests * 0.05;
  function title(h: (typeof t.hours)[0], i: number) {
    if (h.requests === null) return `${hour(h.at)} · not measured`;
    const b = blockedAt(i);
    return `${hour(h.at)} · ${h.requests} ${h.requests === 1 ? "request" : "requests"}${h.errors_5xx ? `, ${h.errors_5xx} answered 5xx` : ""}${h.errors_4xx ? `, ${h.errors_4xx} answered 4xx` : ""}${b ? `, ${b} blocked by the firewall` : ""}`;
  }
</script>

<section aria-labelledby="traffic" data-testid="traffic-card">
  <div class="flex items-baseline justify-between gap-4 mb-3">
    <h2 id="traffic" class="section-title">Traffic, last 24 hours</h2>
    <a href="#/routes" class="text-[13px] text-link hover:underline underline-offset-2 whitespace-nowrap">All routes</a>
  </div>
  {#if !total}
    <p class="riveted px-4 sm:px-5 py-4 text-sm text-muted-foreground">
      {total === null ? "Nothing measured yet. Requests show up here about a minute after the load balancer gets them." : "No HTTP requests in the last 24 hours."}
    </p>
  {:else}
    <div class="riveted px-4 sm:px-5 py-2">
      <dl class="grid grid-cols-3 divide-x">
        <div class="pr-2 py-2 min-w-0">
          <dt class="text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground">Requests</dt>
          <dd class="font-slab font-bold text-[1.4rem] leading-tight tabular-nums">{count(total)}</dd>
          <dd class="text-[12px] text-muted-foreground">{lb.routes} {lb.routes === 1 ? "route" : "routes"} on</dd>
        </div>
        <div class="px-3 sm:px-4 py-2 min-w-0">
          <dt class="text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground">Errors</dt>
          <dd class="font-slab font-bold text-[1.4rem] leading-tight tabular-nums {many(errors, total) ? 'text-destructive' : ''}">{rate(errors, total)}</dd>
          <dd class="text-[12px] text-muted-foreground">{count(errors)} 5xx</dd>
        </div>
        <div class="px-3 sm:px-4 py-2 min-w-0">
          <dt class="text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground" title="95% of requests got their first byte within this">p95</dt>
          <dd class="font-slab font-bold text-[1.4rem] leading-tight tabular-nums">{ms(t.total.p95_ms)}</dd>
          <dd class="text-[12px] text-muted-foreground">p50 {ms(t.total.p50_ms)}</dd>
        </div>
      </dl>
      <!-- Side by side where the card is wide enough, else stacked -->
      <div class="border-t pt-3 pb-1.5 flex flex-wrap gap-x-8 gap-y-3">
        <div class="grow-[3] basis-[17rem] min-w-0">
          <div
            class="flex items-end gap-0.5 border-b border-foreground/20" style="height:{H + 1}px" role="img"
            aria-label="Requests per hour over the last 24 hours, {total} in all, busiest at {hour(top.at)} with {top.requests}. {errors} answered 5xx.{blocked ? ` ${blocked} blocked by the firewall.` : ''}"
          >
            {#each t.hours as h, i}
              {@const bad = h.errors_5xx ?? 0}
              {@const n = h.requests ?? 0}
              <!-- Blocked requests are 4xx, never 5xx: the rest of the bar holds them -->
              {@const blk = Math.min(blockedAt(i), Math.max(0, n - bad))}
              <!-- A few errors or blocks still show: at least 2px of them -->
              {@const badH = bad ? Math.max(2, (bad / max) * H) : 0}
              {@const blkH = blk ? Math.max(2, (blk / max) * H) : 0}
              <div class="flex-1 h-full flex flex-col-reverse" title={title(h, i)}>
                {#if h.requests === null}<div class="w-full h-1 border-t border-dashed border-foreground/30"></div>
                {:else}
                  {#if n > bad + blk || !n}<div class="w-full bg-muted-foreground/60 {bad || blk ? '' : 'rounded-t-[1.5px]'}" style="height:{Math.max(1, (n / max) * H - badH - blkH)}px"></div>{/if}
                  {#if blk}<div class="w-full bg-amber {bad ? '' : 'rounded-t-[1.5px]'}" style="height:{blkH}px" data-blocked={blk}></div>{/if}
                  {#if bad}<div class="w-full rounded-t-[1.5px] bg-destructive" style="height:{badH}px"></div>{/if}
                {/if}
              </div>
            {/each}
          </div>
          <div class="flex justify-between text-[10px] text-muted-foreground mt-1 tabular-nums">
            <span>{hour(t.hours[0].at)}</span><span>{hour(t.hours[12].at)}</span><span>now</span>
          </div>
          <div class="flex flex-wrap items-center gap-x-4 text-[12px] text-muted-foreground mt-1">
            <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-muted-foreground/60"></span>requests</span>
            <span class="inline-flex items-center gap-1.5"><span class="w-2.5 h-2.5 rounded-[2px] bg-destructive"></span>5xx</span>
            {#if blocked}
              <a href="#/firewall/events?action=blocked" class="inline-flex items-center gap-1.5 hover:text-foreground" data-testid="traffic-blocked">
                <span class="w-2.5 h-2.5 rounded-[2px] bg-amber"></span>{count(blocked)} blocked
              </a>
            {/if}
            <span class="ml-auto tabular-nums">busiest hour {count(top.requests)}</span>
          </div>
        </div>
        {#if t.busiest.length}
          <div class="grow-[2] basis-[14rem] min-w-0">
            <h3 class="text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground">Busiest routes</h3>
            <ol class="text-[13px]">
              {#each t.busiest as r (r.id)}
                <li class="border-b last:border-0">
                  <a href="#/routes/{r.id}" class="group block py-1.5" title={r.name}>
                    <span class="flex items-baseline justify-between gap-3">
                      <span class="font-medium truncate group-hover:text-brass">{r.name}</span>
                      <span class="tabular-nums whitespace-nowrap text-muted-foreground">
                        {#if r.blocked}<span class="text-warning">{count(r.blocked)} blocked</span>{" · "}{/if}{#if r.errors_5xx}<span class={many(r.errors_5xx, r.requests) ? "text-destructive font-medium" : ""}>{rate(r.errors_5xx, r.requests)} 5xx</span>{" · "}{/if}{count(r.requests)}
                      </span>
                    </span>
                    <span class="block mt-1 h-1 rounded-full bg-foreground/10">
                      <span class="block h-full rounded-full bg-muted-foreground/70" style="width:{Math.max(1, (r.requests / busiestMax) * 100)}%"></span>
                    </span>
                  </a>
                </li>
              {/each}
            </ol>
          </div>
        {/if}
      </div>
    </div>
  {/if}
</section>
