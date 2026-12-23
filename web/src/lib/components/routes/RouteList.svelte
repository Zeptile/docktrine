<script lang="ts">
  // Every route, problems first: search, filters and a page, all kept in
  // the address (#/routes?q=&source=&kind=&state=&page=) so Back works.
  import { tick } from "svelte";
  import type { LBRoute, LBStatus, LBCertificates, RoutesState, RouteSparklines, RouteState } from "$lib/api";
  import StatusBadge from "../ui/StatusBadge.svelte";
  import Spark from "../dashboard/Spark.svelte";
  import RoutesDiagram from "./RoutesDiagram.svelte";
  import TestURL from "./TestURL.svelte";
  import { Search, X, ChevronLeft, ChevronRight } from "lucide-svelte";
  import { sourceLabel, targets, to, policy, portState, portLabel, certSummary, health, manyErrors, errorRate, levelClass, count, isL4 } from "./util";
  import AppIcon from "../ui/AppIcon.svelte";

  let { routes, status, certs, live, sparks, query }: {
    routes: LBRoute[];
    status: LBStatus | null;
    certs: LBCertificates | null;
    live: RoutesState | null;
    sparks: RouteSparklines | null;
    query: string;
  } = $props();

  const PAGE = 50;
  let q = $state("");
  let source = $state("");
  let kind = $state("");
  let stateF = $state("");
  let page = $state(1);
  let listTop = $state<HTMLElement>();

  // The address is the truth: Back and Forward land here with a new query
  $effect.pre(() => {
    const p = new URLSearchParams(query);
    q = p.get("q") ?? "";
    source = p.get("source") ?? "";
    kind = p.get("kind") ?? "";
    stateF = p.get("state") ?? "";
    page = Math.max(1, Number(p.get("page")) || 1);
  });

  function hrefWith(c: Partial<{ q: string; source: string; kind: string; state: string; page: number }>) {
    const v = { q, source, kind, state: stateF, page: 1, ...c };
    const p = new URLSearchParams();
    if (v.q.trim()) p.set("q", v.q.trim());
    if (v.source) p.set("source", v.source);
    if (v.kind) p.set("kind", v.kind);
    if (v.state) p.set("state", v.state);
    if (v.page > 1) p.set("page", String(v.page));
    const s = p.toString();
    return s ? `#/routes?${s}` : "#/routes";
  }

  // Typing replaces the history entry; filters and pages add one
  function onSearch() {
    page = 1;
    history.replaceState(history.state, "", hrefWith({ q }));
  }

  async function goPage(n: number, e: MouseEvent) {
    e.preventDefault();
    location.hash = hrefWith({ page: n });
    await tick();
    if (listTop && listTop.getBoundingClientRect().top < 0) listTop.scrollIntoView();
  }

  let byId = $derived(new Map((live?.routes ?? []).map((s) => [s.id, s])));
  let served = $derived(certs ? new Map(certs.served.map((c) => [c.hostname, c])) : null);
  let sparkOf = $derived(new Map((sparks?.routes ?? []).map((s) => [s.id, s])));

  // What's wrong with a route, in a few words each
  function problems(r: LBRoute, st: RouteState | undefined) {
    const out: string[] = [];
    if (!r.enabled) return out;
    const h = health(r, st, live?.error ?? null);
    if (h.level === "bad" || h.level === "warn") out.push(h.text);
    const ps = portState(r, status);
    if (ps && ps.state !== "open") out.push(portLabel[ps.state] ?? ps.state);
    const c = certSummary(r, served);
    if (c?.level === "bad") out.push(c.text === "none yet" ? "no certificate" : `certificate ${c.text}`);
    if (manyErrors(st)) out.push(`${Math.round(errorRate(st) * 100)}% errors`);
    return out;
  }

  type Row = { r: LBRoute; st?: RouteState; problems: string[]; text: string };
  let rows = $derived(
    routes
      .map((r): Row => {
        const st = byId.get(r.id);
        const text = [r.name, r.app ? `${r.app}/${r.env}` : "", ...(r.hostnames ?? []), ...targets(r), ...r.backends.map((b) => b.address), r.listen_port ? String(r.listen_port) : "", ...(st?.backends ?? []).map((b) => b.node ?? "")]
          .join(" ")
          .toLowerCase();
        return { r, st, problems: problems(r, st), text };
      })
      .sort((a, b) => Number(b.problems.length > 0) - Number(a.problems.length > 0) || Number(b.r.enabled) - Number(a.r.enabled) || a.r.name.localeCompare(b.r.name))
  );

  let shown = $derived.by(() => {
    const words = q.trim().toLowerCase().split(/\s+/).filter(Boolean);
    return rows.filter(
      (x) =>
        words.every((w) => x.text.includes(w)) &&
        (!source || x.r.source === source) &&
        (!kind || x.r.kind === kind) &&
        (!stateF || (stateF === "problems" ? x.problems.length > 0 : stateF === "off" ? !x.r.enabled : x.r.enabled))
    );
  });
  let pages = $derived(Math.max(1, Math.ceil(shown.length / PAGE)));
  let current = $derived(Math.min(page, pages));
  let pageRows = $derived(shown.slice((current - 1) * PAGE, current * PAGE));
  let problemCount = $derived(rows.filter((x) => x.problems.length).length);
  let filtered = $derived(!!(q.trim() || source || kind || stateF));

  const light: Record<string, string> = { ok: "succeeded", warn: "pending", bad: "failed", none: "exited" };

  // The last day's counts as a share of their highest, for the sparkline
  function sparkPoints(id: number) {
    const s = sparkOf.get(id);
    if (!s || !sparks) return [];
    const max = Math.max(1, ...s.counts.map((c) => c ?? 0));
    const start = new Date(sparks.since).getTime();
    return s.counts.flatMap((c, i) => (c === null ? [] : [{ at: new Date(start + (i + 0.5) * sparks!.step_seconds * 1000).toISOString(), value: (100 * c) / max }]));
  }
  const dayTotal = (id: number) => sparkOf.get(id)?.counts.reduce<number>((a, c) => a + (c ?? 0), 0) ?? 0;

  const selectClass = "input h-9 w-auto py-0 pr-8 text-sm";
</script>

<TestURL />

{#if routes.length === 0}
  <p class="text-sm text-muted-foreground">No routes yet. Apps get theirs when they're deployed through the load balancer.</p>
{:else}
  <div class="flex flex-wrap items-center gap-2 mb-3" bind:this={listTop} role="search" aria-label="Routes">
    <div class="relative grow basis-64 max-w-md">
      <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" />
      <input type="search" bind:value={q} oninput={onSearch} class="input h-9 pl-9" placeholder="Search names, hostnames, nodes, ports" aria-label="Search routes" autocomplete="off" spellcheck="false" />
    </div>
    <select class={selectClass} aria-label="Filter by source" value={source} onchange={(e) => (location.hash = hrefWith({ source: e.currentTarget.value }))}>
      <option value="">Any source</option>
      <option value="generated">Apps</option>
      <option value="custom">Custom</option>
      <option value="imported">Imported</option>
      <option value="system">Docktrine</option>
    </select>
    <select class={selectClass} aria-label="Filter by kind" value={kind} onchange={(e) => (location.hash = hrefWith({ kind: e.currentTarget.value }))}>
      <option value="">Any kind</option>
      <option value="http">HTTP</option>
      <option value="tcp">TCP</option>
      <option value="udp">UDP</option>
    </select>
    <select class={selectClass} aria-label="Filter by state" value={stateF} onchange={(e) => (location.hash = hrefWith({ state: e.currentTarget.value }))}>
      <option value="">Any state</option>
      <option value="problems">Problems ({problemCount})</option>
      <option value="on">On</option>
      <option value="off">Off</option>
    </select>
    {#if filtered}
      <a href="#/routes" class="h-9 px-2 inline-flex items-center gap-1 text-sm text-muted-foreground hover:text-foreground"><X class="size-4" /> Clear</a>
    {/if}
  </div>
  <p class="sr-only" aria-live="polite">{shown.length} route{shown.length === 1 ? "" : "s"}{filtered ? " match" : ""}</p>

  {#if shown.length}
    <RoutesDiagram rows={shown} {live} filter={[q.trim(), source, kind, stateF].join("|")} nodeHref={(n) => hrefWith({ q: n })} />
  {/if}

  {#if shown.length === 0}
    <p class="text-sm text-muted-foreground py-6">No routes match. <a href="#/routes" class="text-link hover:underline">Show them all</a></p>
  {:else}
    <div class="riveted relative">
      <div class="hidden md:grid grid-cols-[minmax(0,1.6fr)_minmax(0,1.8fr)_minmax(0,1.1fr)_9rem_5.5rem] gap-x-4 px-4 py-2.5 border-b text-[11px] uppercase tracking-[0.12em] text-muted-foreground font-medium" aria-hidden="true">
        <span>Route</span><span>Where to</span><span>Balancing</span><span>Last day</span><span>{certs ? "Certificate" : ""}</span>
      </div>
      <ul data-testid="routes">
        {#each pageRows as { r, st, problems: probs } (r.id)}
          {@const h = health(r, st, live?.error ?? null)}
          {@const t = targets(r)}
          {@const c = certSummary(r, served)}
          {@const pts = sparkPoints(r.id)}
          <li class="relative border-b last:border-0 px-4 py-2.5 grid gap-x-4 gap-y-1 grid-cols-[minmax(0,1fr)_auto] md:grid-cols-[minmax(0,1.6fr)_minmax(0,1.8fr)_minmax(0,1.1fr)_9rem_5.5rem] hover:bg-muted/50 focus-within:bg-muted/50" data-testid="route-row">
            <div class="min-w-0">
              <div class="flex items-center gap-2 min-w-0">
                <span title={h.title} class="shrink-0"><StatusBadge status={light[h.level]} label={false} /></span>
                <AppIcon app={r.app ? `${r.app}/${r.env}` : r.name} class="size-4 text-brass" />
                <a href="#/routes/{r.id}" class="font-semibold truncate after:absolute after:inset-0 focus-visible:outline-none" title={r.name}>{r.name}</a>
              </div>
              <div class="text-[12px] text-muted-foreground pl-5 md:truncate">
                {#if r.source === "generated" && r.app}<a href="#/apps/{encodeURIComponent(r.app)}/{encodeURIComponent(r.env ?? '')}" class="relative z-[1] text-link hover:underline">app {r.app}/{r.env}</a>{:else}{sourceLabel[r.source]}{/if}
                · {r.kind.toUpperCase()} ·
                <span class={levelClass[h.level]} title={h.title} data-testid="route-health">{h.text}</span>
                {#if probs.some((p) => p !== h.text)}<span class="text-destructive"> · {probs.filter((p) => p !== h.text).join(", ")}</span>{/if}
              </div>
            </div>
            <div class="min-w-0 col-span-2 md:col-span-1 order-3 md:order-none font-mono text-[12.5px] pl-5 md:pl-0">
              <div class="truncate" title={t.join("\n")}>{t[0] ?? "-"}{#if t.length > 1}<span class="text-muted-foreground font-sans"> +{t.length - 1} more</span>{/if}</div>
              <div class="truncate text-muted-foreground" title={to(r)}>→ {to(r) || "-"}</div>
            </div>
            <div class="hidden md:block min-w-0 text-[12.5px] text-muted-foreground" data-testid="route-policy">
              <span class="line-clamp-2" title={policy(r)}>{policy(r) || (r.backends.length > 1 ? `${r.backends.length} backends, round robin` : r.options.redirect ? "-" : "one backend")}</span>
            </div>
            <div class="min-w-0 w-28 md:w-auto text-[12px]" data-testid="route-traffic">
              {#if r.enabled}
                <div class="text-muted-foreground" title="Requests {isL4(r) ? '(connections)' : ''} per hour over the last day">
                  <Spark points={pts} title="{r.name}: {count(dayTotal(r.id))} {isL4(r) ? (r.kind === 'udp' ? 'sessions' : 'connections') : 'requests'} in the last day" />
                </div>
                <div class="flex justify-between gap-2 tabular-nums">
                  {#if st && !st.traffic.measured}<span class="text-muted-foreground" title={st.traffic.why}>not measured</span>
                  {:else if st}
                    {@const n = isL4(r) ? st.traffic.connections : st.traffic.requests}
                    <span title="In the last {Math.round(st.traffic.seconds / 60)} minutes">{count(n)}<span class="text-muted-foreground"> /5m</span></span>
                    {#if manyErrors(st)}<span class="text-destructive">{Math.round(errorRate(st) * 100)}% 5xx</span>{:else if st.traffic.p95_ms !== null}<span class="text-muted-foreground" title="p95 latency">{Math.round(st.traffic.p95_ms)} ms</span>{/if}
                  {:else}<span class="text-muted-foreground">-</span>{/if}
                </div>
              {:else}<span class="text-muted-foreground">off</span>{/if}
            </div>
            <div class="hidden md:block text-[12.5px] whitespace-nowrap {c ? levelClass[c.level] : ''}" title={c?.title} data-testid="cert-cell">{c?.text ?? ""}</div>
          </li>
        {/each}
      </ul>
    </div>
    <nav class="mt-3 flex items-center justify-between gap-3 text-sm text-muted-foreground" aria-label="Pages of routes">
      <span>{(current - 1) * PAGE + 1}–{Math.min(current * PAGE, shown.length)} of {shown.length}{filtered ? ` (${routes.length} in all)` : ""}</span>
      {#if pages > 1}
        <span class="flex items-center gap-1">
          {#if current > 1}<a href={hrefWith({ page: current - 1 })} onclick={(e) => goPage(current - 1, e)} class="h-8 px-2 inline-flex items-center rounded-md hover:bg-muted hover:text-foreground" aria-label="Previous page"><ChevronLeft class="size-4" /></a>{/if}
          <span>Page {current} of {pages}</span>
          {#if current < pages}<a href={hrefWith({ page: current + 1 })} onclick={(e) => goPage(current + 1, e)} class="h-8 px-2 inline-flex items-center rounded-md hover:bg-muted hover:text-foreground" aria-label="Next page"><ChevronRight class="size-4" /></a>{/if}
        </span>
      {/if}
    </nav>
  {/if}
{/if}
