<script lang="ts">
  // The firewall's events, newest first, or counted by rule, route or
  // client. On the Firewall page the filters live in the address; on a
  // route's page the route is fixed.
  import { onMount } from "svelte";
  import { api, ApiError, type LBRoute, type WAFEvent, type WAFEventCount } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Segments from "../ui/Segments.svelte";
  import { X } from "lucide-svelte";
  import ExclusionForm from "./ExclusionForm.svelte";
  import { ACTIONS, WINDOWS, apiFilter, pageLink, ruleLabel, settable, type PageFilter } from "./util";

  let { filter, onfilter, routes = [], fixedRoute, manage = false, onchange }: {
    filter: PageFilter;
    onfilter: (f: PageFilter) => void;
    // For the route filter and names
    routes?: LBRoute[];
    // On a route's page: only its events
    fixedRoute?: number;
    // routes.manage: an event's rule can be turned off on its route
    manage?: boolean;
    onchange?: () => void;
  } = $props();

  // The event whose rule is being turned off
  let allowing = $state<{ event: WAFEvent; route: LBRoute } | null>(null);
  // Its route, when its firewall can be changed here (not apps' routes)
  function allowable(e: WAFEvent): LBRoute | undefined {
    if (!manage || e.rule_id < 1 || !e.route_id) return undefined;
    const r = routes.find((r) => r.id === e.route_id);
    return r && settable(r) ? r : undefined;
  }

  const PAGE = 50;
  let events = $state<WAFEvent[] | null>(null);
  let before = $state<number | null>(null);
  let groups = $state<WAFEventCount[] | null>(null);
  let error = $state<string | null>(null);
  let loadingMore = $state(false);
  // The client and rule fields, applied on Enter or leaving them
  // (set from the filter by the effect below)
  let client = $state("");
  let rule = $state("");

  let f = $derived<PageFilter>({ ...filter, ...(fixedRoute ? { route: fixedRoute } : {}) });
  let key = $derived(JSON.stringify(f));

  async function load() {
    try {
      const q = apiFilter(f);
      if (f.by) {
        groups = (await api.firewall.counts(f.by, q)).groups;
      } else {
        const page = await api.firewall.events(q, undefined, PAGE);
        // Refreshing keeps the pages already loaded below
        const more = events && events.length > PAGE ? events.filter((e) => e.id < (page.events[page.events.length - 1]?.id ?? 0)) : [];
        events = [...page.events, ...more];
        if (!more.length) before = page.before;
      }
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the events";
    }
  }

  async function loadMore() {
    if (!before) return;
    loadingMore = true;
    try {
      const page = await api.firewall.events(apiFilter(f), before, PAGE);
      events = [...(events ?? []), ...page.events];
      before = page.before;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the events";
    } finally {
      loadingMore = false;
    }
  }

  // A new filter starts again from the newest
  $effect(() => {
    void key;
    events = null;
    groups = null;
    before = null;
    load();
  });

  // Docktrine reads the gateway every 10 s
  onMount(() => {
    const t = setInterval(() => !document.hidden && load(), 10_000);
    return () => clearInterval(t);
  });

  function set(change: Partial<PageFilter>) {
    onfilter({ ...filter, ...change });
  }

  function applyText() {
    const r = rule.trim();
    if (r && !/^\d+$/.test(r)) return;
    const c = client.trim();
    if (c !== (filter.client ?? "") || (r ? Number(r) : undefined) !== filter.rule) set({ client: c || undefined, rule: r ? Number(r) : undefined });
  }

  // A group's row narrows the list to it
  function open(g: WAFEventCount) {
    if (f.by === "rule") set({ by: "", rule: Number(g.key) });
    else if (f.by === "route") set({ by: "", route: g.key ? Number(g.key) : undefined });
    else set({ by: "", client: g.key });
  }

  let routeName = (id: number | null) => (id ? routes.find((r) => r.id === id)?.name : undefined);
  let httpRoutes = $derived(routes.filter((r) => r.kind === "http"));
  let active = $derived(!!(f.rule !== undefined || f.client || f.action || (!fixedRoute && f.route !== undefined)));
  const actionClass: Record<string, string> = { blocked: "text-destructive", would_block: "text-warning", logged: "text-muted-foreground" };
  let byOptions = $derived([
    { id: "" as const, label: "Events" },
    { id: "rule" as const, label: "By rule" },
    ...(fixedRoute ? [] : [{ id: "route" as const, label: "By route" }]),
    { id: "client" as const, label: "By client" },
  ]);
  // The text fields follow the filter when it changes from elsewhere
  $effect(() => {
    client = filter.client ?? "";
    rule = filter.rule !== undefined ? String(filter.rule) : "";
  });
</script>

<div class="flex flex-wrap items-end gap-3 mb-4" data-testid="event-filters">
  <Segments options={byOptions} bind:value={() => filter.by ?? "", (v) => set({ by: v })} label="Show" />
  {#if !fixedRoute}
    <label class="text-[13px]">
      <span class="sr-only">Route</span>
      <select class="input h-9 w-48" value={f.route ?? ""} onchange={(e) => set({ route: e.currentTarget.value ? Number(e.currentTarget.value) : undefined })} aria-label="Route">
        <option value="">Every route</option>
        {#each httpRoutes as r}<option value={r.id}>{r.name}</option>{/each}
      </select>
    </label>
  {/if}
  <select class="input h-9 w-40 text-[13px]" value={f.action ?? ""} onchange={(e) => set({ action: e.currentTarget.value || undefined })} aria-label="Action">
    <option value="">Any action</option>
    {#each Object.entries(ACTIONS) as [id, label]}<option value={id}>{label}</option>{/each}
  </select>
  <input class="input h-9 w-28 font-mono text-[13px]" placeholder="Rule ID" aria-label="Rule" bind:value={rule} onchange={applyText} onkeydown={(e) => e.key === "Enter" && applyText()} />
  <input class="input h-9 w-40 font-mono text-[13px]" placeholder="Client address" aria-label="Client" bind:value={client} onchange={applyText} onkeydown={(e) => e.key === "Enter" && applyText()} />
  <select class="input h-9 w-40 text-[13px]" value={f.window ?? "24h"} onchange={(e) => set({ window: e.currentTarget.value })} aria-label="Time">
    {#each WINDOWS as w}<option value={w.id}>{w.label}</option>{/each}
  </select>
  {#if active}
    <Button size="sm" variant="ghost" onclick={() => onfilter({ window: filter.window, by: filter.by })}><X /> Clear filters</Button>
  {/if}
</div>

{#if error}
  <Alert>{error}</Alert>
{:else if f.by}
  {#if !groups}
    <p class="text-sm text-muted-foreground">Loading…</p>
  {:else if !groups.length}
    <p class="text-sm text-muted-foreground" data-testid="no-events">No events{active ? " match these filters" : ""} in this time.</p>
  {:else}
    <div class="riveted overflow-x-auto">
      <table class="w-full text-[13px]" data-testid="event-groups">
        <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
          <tr class="border-b">
            <th class="font-medium px-4 py-2.5">{f.by === "rule" ? "Rule" : f.by === "route" ? "Route" : "Client"}</th>
            <th class="font-medium px-3 py-2.5 text-right">Events</th>
            <th class="font-medium px-3 py-2.5 text-right">Requests</th>
            <th class="font-medium px-3 py-2.5 text-right">Blocked</th>
            <th class="font-medium px-3 py-2.5">Last</th>
          </tr>
        </thead>
        <tbody>
          {#each groups as g (g.key)}
            <tr class="border-b last:border-0 hover:bg-muted/50 cursor-pointer" onclick={() => open(g)} data-testid="event-group">
              <td class="px-4 py-2">
                {#if f.by === "rule"}
                  <span class="font-mono">{g.key === "0" ? "Body over the limit" : g.key}</span>
                  {#if g.message}<span class="block text-muted-foreground">{g.message}</span>{/if}
                {:else if f.by === "route"}
                  {g.route_name ?? (g.key ? `Route ${g.key} (deleted)` : "No route")}
                  {#if g.app}<span class="text-muted-foreground"> · {g.app}/{g.env}</span>{/if}
                {:else}
                  <span class="font-mono">{g.key}</span>
                {/if}
              </td>
              <td class="px-3 py-2 text-right tabular-nums">{g.events.toLocaleString()}</td>
              <td class="px-3 py-2 text-right tabular-nums">{g.requests.toLocaleString()}</td>
              <td class="px-3 py-2 text-right tabular-nums {g.blocked ? 'text-destructive' : ''}">{g.blocked.toLocaleString()}</td>
              <td class="px-3 py-2 whitespace-nowrap text-muted-foreground" title={g.last}>{timeAgo(g.last)}</td>
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
  {/if}
{:else if !events}
  <p class="text-sm text-muted-foreground">Loading…</p>
{:else if !events.length}
  <p class="text-sm text-muted-foreground" data-testid="no-events">No events{active ? " match these filters" : ""} in this time.</p>
{:else}
  <div class="riveted overflow-x-auto">
    <table class="w-full text-[13px]" data-testid="events">
      <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
        <tr class="border-b">
          <th class="font-medium px-4 py-2.5">When</th>
          <th class="font-medium px-3 py-2.5">Action</th>
          <th class="font-medium px-3 py-2.5">Rule</th>
          <th class="font-medium px-3 py-2.5">Request</th>
          <th class="font-medium px-3 py-2.5">Client</th>
          {#if !fixedRoute}<th class="font-medium px-3 py-2.5">Route</th>{/if}
        </tr>
      </thead>
      <tbody>
        {#each events as e (e.id)}
          <tr class="border-b last:border-0 align-top" data-testid="event">
            <td class="px-4 py-2 whitespace-nowrap" title={e.time}>
              {timeAgo(e.time)}
              {#if pageLink(e.links.logs)}<a class="block text-[12px] text-link hover:underline" href={pageLink(e.links.logs)}>Logs then</a>{/if}
            </td>
            <td class="px-3 py-2 whitespace-nowrap font-medium {actionClass[e.action]}">{ACTIONS[e.action]}</td>
            <td class="px-3 py-2 max-w-sm">
              <button class="font-mono hover:underline" title="Only this rule" onclick={() => set({ rule: e.rule_id })}>{ruleLabel(e)}</button>
              <span class="block text-muted-foreground">{e.message}</span>
              {#if e.variable}<span class="block font-mono text-[12px] text-muted-foreground break-all">{e.variable}{e.value ? `: ${e.value}` : ""}</span>{/if}
              {#if allowable(e)}
                <button class="text-[12px] text-link hover:underline" data-testid="allow-rule" onclick={() => (allowing = { event: e, route: allowable(e)! })}>Allow this rule…</button>
              {/if}
            </td>
            <td class="px-3 py-2 max-w-xs">
              <span class="font-mono break-all">{e.method} {e.host}{e.path}</span>
            </td>
            <td class="px-3 py-2 whitespace-nowrap"><button class="font-mono hover:underline" title="Only this client" onclick={() => set({ client: e.client })}>{e.client}</button></td>
            {#if !fixedRoute}
              <td class="px-3 py-2 whitespace-nowrap">
                {#if pageLink(e.links.route)}<a class="text-link hover:underline" href={pageLink(e.links.route)}>{e.route_name ?? routeName(e.route_id) ?? `Route ${e.route_id}`}</a>
                {:else}<span class="text-muted-foreground">{e.route_id ? `Route ${e.route_id}` : "-"}</span>{/if}
                {#if e.app}<span class="block text-[12px] text-muted-foreground">{e.app}/{e.env}</span>{/if}
              </td>
            {/if}
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
  {#if before}
    <div class="mt-3 flex justify-center">
      <Button size="sm" variant="outline" onclick={loadMore} disabled={loadingMore}>Older events</Button>
    </div>
  {/if}
{/if}

{#if allowing}
  <ExclusionForm open route={allowing.route} event={allowing.event} onclose={() => (allowing = null)} onsaved={() => { allowing = null; onchange?.(); }} />
{/if}
