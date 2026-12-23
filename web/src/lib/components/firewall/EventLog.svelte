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
  import { X, ChevronDown } from "lucide-svelte";
  import ExclusionForm from "./ExclusionForm.svelte";
  import { ACTIONS, BAN_RULE, RATE_LIMIT_RULE, WINDOWS, apiFilter, pageLink, ruleLabel, settable, type PageFilter } from "./util";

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
    if (!manage || e.rule_id < 1 || e.rule_id === RATE_LIMIT_RULE || e.rule_id === BAN_RULE || !e.route_id) return undefined;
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
    expanded = null;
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
  const actionClass: Record<string, string> = {
    blocked: "text-destructive border-destructive/40 bg-destructive/[0.07]",
    would_block: "text-warning border-warning/50 bg-warning/[0.08]",
    logged: "text-muted-foreground border-border",
  };
  // The event whose details are open
  let expanded = $state<number | null>(null);
  // The filters in use, each one a chip that takes it away
  let chips = $derived([
    ...(!fixedRoute && f.route !== undefined ? [{ key: "route", label: `Route ${routeName(f.route) ?? f.route}`, clear: { route: undefined } }] : []),
    ...(f.action ? [{ key: "action", label: ACTIONS[f.action as keyof typeof ACTIONS] ?? f.action, clear: { action: undefined } }] : []),
    ...(f.rule !== undefined ? [{ key: "rule", label: `Rule ${f.rule}`, clear: { rule: undefined } }] : []),
    ...(f.client ? [{ key: "client", label: `Client ${f.client}`, clear: { client: undefined } }] : []),
  ]);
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

<div class="flex flex-wrap items-center gap-2 mb-3" data-testid="event-filters">
  <Segments options={byOptions} bind:value={() => filter.by ?? "", (v) => set({ by: v })} label="Show" />
  <select class="input h-9 w-40 text-[13px]" value={f.window ?? "24h"} onchange={(e) => set({ window: e.currentTarget.value })} aria-label="Time">
    {#each WINDOWS as w}<option value={w.id}>{w.label}</option>{/each}
  </select>
  <span class="hidden sm:block w-px h-6 bg-border mx-1" aria-hidden="true"></span>
  {#if !fixedRoute}
    <select class="input h-9 w-44 text-[13px]" value={f.route ?? ""} onchange={(e) => set({ route: e.currentTarget.value ? Number(e.currentTarget.value) : undefined })} aria-label="Route">
      <option value="">Every route</option>
      {#each httpRoutes as r}<option value={r.id}>{r.name}</option>{/each}
    </select>
  {/if}
  <select class="input h-9 w-36 text-[13px]" value={f.action ?? ""} onchange={(e) => set({ action: e.currentTarget.value || undefined })} aria-label="Action">
    <option value="">Any action</option>
    {#each Object.entries(ACTIONS) as [id, label]}<option value={id}>{label}</option>{/each}
  </select>
  <input class="input h-9 w-28 font-mono text-[13px]" placeholder="Rule ID" aria-label="Rule" inputmode="numeric" bind:value={rule} onchange={applyText} onkeydown={(e) => e.key === "Enter" && applyText()} />
  <input class="input h-9 w-40 font-mono text-[13px]" placeholder="Client address" aria-label="Client" bind:value={client} onchange={applyText} onkeydown={(e) => e.key === "Enter" && applyText()} />
</div>

{#if chips.length}
  <div class="flex flex-wrap items-center gap-1.5 mb-4" data-testid="filter-chips">
    {#each chips as c (c.key)}
      <button class="inline-flex items-center gap-1 rounded-full border bg-background pl-2.5 pr-1.5 py-0.5 text-[12px] hover:border-brass" onclick={() => set(c.clear)} aria-label="Stop filtering by {c.label}">
        {c.label}<X class="size-3.5 text-muted-foreground" />
      </button>
    {/each}
    {#if chips.length > 1}<button class="text-[12px] text-link hover:underline ml-1" onclick={() => onfilter({ window: filter.window, by: filter.by })}>Clear all</button>{/if}
  </div>
{:else}
  <div class="mb-4"></div>
{/if}

{#if error}
  <Alert>{error}</Alert>
{:else if f.by}
  {#if !groups}
    <p class="text-sm text-muted-foreground">Loading…</p>
  {:else if !groups.length}
    <p class="text-sm text-muted-foreground" data-testid="no-events">No events{active ? " match these filters" : ""} in this time.</p>
  {:else}
    <div class="riveted overflow-x-auto relative">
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
                  <span class="font-mono">{g.key === "0" ? "Body over the limit" : g.key === String(RATE_LIMIT_RULE) ? "Rate limit" : g.key === String(BAN_RULE) ? "Ban" : g.key}</span>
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
  <div class="riveted overflow-x-auto relative">
    <table class="w-full text-[13px]" data-testid="events">
      <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
        <tr class="border-b">
          <th class="font-medium px-4 py-2.5 w-24">When</th>
          <th class="font-medium px-3 py-2.5 w-28">Action</th>
          <th class="font-medium px-3 py-2.5">Rule</th>
          <th class="font-medium px-3 py-2.5">Request</th>
          <th class="font-medium px-3 py-2.5">Client</th>
          {#if !fixedRoute}<th class="font-medium px-3 py-2.5">Route</th>{/if}
          <th class="w-8"><span class="sr-only">Details</span></th>
        </tr>
      </thead>
      <tbody>
        {#each events as e (e.id)}
          {@const open = expanded === e.id}
          <tr class="border-b last:border-0 cursor-pointer hover:bg-muted/40 {open ? 'bg-muted/40' : ''}" data-testid="event" onclick={() => (expanded = open ? null : e.id)}>
            <td class="px-4 py-2 whitespace-nowrap text-muted-foreground" title={e.time}>{timeAgo(e.time)}</td>
            <td class="px-3 py-2 whitespace-nowrap"><span class="inline-block rounded-full border px-2 py-px text-[12px] font-medium {actionClass[e.action]}">{ACTIONS[e.action]}</span></td>
            <td class="px-3 py-2 max-w-[22rem]">
              <span class="flex items-baseline gap-2 min-w-0"><span class="font-mono shrink-0">{e.rule_id === 0 ? "body" : e.rule_id === RATE_LIMIT_RULE ? "limit" : e.rule_id === BAN_RULE ? "ban" : e.rule_id}</span><span class="truncate text-muted-foreground" title={e.message}>{e.message}</span></span>
            </td>
            <td class="px-3 py-2 max-w-[18rem]"><span class="block truncate font-mono" title="{e.method} {e.host}{e.path}"><span class="text-muted-foreground">{e.method}</span> {e.path}</span></td>
            <td class="px-3 py-2 whitespace-nowrap font-mono">{e.client}</td>
            {#if !fixedRoute}
              <td class="px-3 py-2 whitespace-nowrap">{e.route_name ?? routeName(e.route_id) ?? (e.route_id ? `Route ${e.route_id}` : "-")}</td>
            {/if}
            <td class="pr-3 py-2 text-muted-foreground"><button class="grid place-items-center size-6 rounded hover:bg-muted" aria-expanded={open} aria-label="Details of this event" onclick={(ev) => { ev.stopPropagation(); expanded = open ? null : e.id; }}><ChevronDown class="size-4 transition-transform {open ? 'rotate-180' : ''}" /></button></td>
          </tr>
          {#if open}
            <tr class="border-b last:border-0 bg-muted/40" data-testid="event-detail">
              <td colspan={fixedRoute ? 6 : 7} class="px-4 pb-4 pt-1">
                <div class="grid md:grid-cols-[minmax(0,3fr)_minmax(0,2fr)] gap-x-8 gap-y-3">
                  <div class="min-w-0 space-y-2">
                    <p><span class="font-mono font-medium">{ruleLabel(e)}</span> <span>{e.message}</span></p>
                    {#if e.variable}
                      <pre class="rounded-md border bg-background px-3 py-2 font-mono text-[12px] whitespace-pre-wrap break-all"><span class="text-muted-foreground">{e.variable}</span>{e.value ? `\n${e.value}` : ""}</pre>
                    {/if}
                    <p class="font-mono text-[12px] break-all">{e.method} {e.host}{e.path}</p>
                  </div>
                  <div class="min-w-0 text-[12px] space-y-1">
                    <p class="text-muted-foreground">{new Date(e.time).toLocaleString()} · request <span class="font-mono">{e.request_id}</span></p>
                    {#if !fixedRoute && pageLink(e.links.route)}<p>Route <a class="text-link hover:underline" href={pageLink(e.links.route)}>{e.route_name ?? routeName(e.route_id)}</a>{#if e.app}<span class="text-muted-foreground"> · {e.app}/{e.env}</span>{/if}</p>{/if}
                    <div class="flex flex-wrap gap-1.5 pt-1">
                      {#if e.rule_id && f.rule !== e.rule_id}<Button size="sm" variant="outline" onclick={() => set({ rule: e.rule_id })}>{e.rule_id === RATE_LIMIT_RULE ? "Only rate limits" : e.rule_id === BAN_RULE ? "Only bans" : `Only rule ${e.rule_id}`}</Button>{/if}
                      {#if f.client !== e.client}<Button size="sm" variant="outline" onclick={() => set({ client: e.client })}>Only this client</Button>{/if}
                      {#if pageLink(e.links.logs)}<a class="inline-flex items-center h-8 px-2.5 rounded-md border border-input bg-card text-[13px] hover:bg-muted hover:border-foreground/30" href={pageLink(e.links.logs)}>Logs then</a>{/if}
                      {#if allowable(e)}
                        <Button size="sm" variant="outline" data-testid="allow-rule" onclick={() => (allowing = { event: e, route: allowable(e)! })}>Allow this rule…</Button>
                      {/if}
                    </div>
                  </div>
                </div>
              </td>
            </tr>
          {/if}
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
