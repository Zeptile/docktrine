<script lang="ts">
  // The Firewall page (#/firewall[?filters]): the global default, each HTTP
  // route's mode, and the events. Changes go through FirewallForm, which
  // checks them first. Without routes.view, only the events of one's apps.
  import { onMount } from "svelte";
  import { api, ApiError, type LBRoute, type LBSettings, type WAFEventCount } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import { Pencil } from "lucide-svelte";
  import EventLog from "./firewall/EventLog.svelte";
  import FirewallForm from "./firewall/FirewallForm.svelte";
  import PatchSet from "./firewall/PatchSet.svelte";
  import FindingsOverview from "./findings/Overview.svelte";
  import { describe, effective, followsDefault, inspectable, settable, readQuery, writeQuery, bytes, type PageFilter } from "./firewall/util";
  import { sourceLabel } from "./routes/util";

  let { query = "" }: { query?: string } = $props();

  let routes = $state<LBRoute[] | null>(null);
  let settings = $state<LBSettings | null>(null);
  let counts = $state<Map<string, WAFEventCount>>(new Map());
  let error = $state<string | null>(null);
  let view = $derived($canEverywhere("routes.view"));
  let manage = $derived($canEverywhere("routes.manage"));
  // The form: the default (null route) or a route
  let editing = $state<{ route?: LBRoute } | null>(null);

  let filter = $derived(readQuery(query));
  let http = $derived((routes ?? []).filter(inspectable));
  let def = $derived(settings?.firewall ?? { mode: "off" as const });

  async function load() {
    try {
      const [list, s] = await Promise.all([api.routes.list(), view ? api.lb.settings() : Promise.resolve(null)]);
      routes = list;
      settings = s;
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the firewall";
    }
    loadCounts();
  }

  async function loadCounts() {
    try {
      const since = new Date(Date.now() - 24 * 3600_000).toISOString().replace(/\.\d+Z$/, "Z");
      const c = await api.firewall.counts("route", { since }, 1000);
      counts = new Map(c.groups.map((g) => [g.key, g]));
    } catch {
      counts = new Map();
    }
  }

  onMount(() => {
    load();
    // As often as Docktrine reads the gateway
    const t = setInterval(() => !document.hidden && loadCounts(), 10_000);
    return () => clearInterval(t);
  });

  function onfilter(f: PageFilter) {
    const q = writeQuery(f);
    location.hash = q ? `#/firewall?${q}` : "#/firewall";
  }

  const modeClass: Record<string, string> = { off: "text-muted-foreground", detect: "text-warning", block: "text-success" };
</script>

<header class="mb-6">
  <h1 class="page-title">Firewall</h1>
  <p class="text-muted-foreground mt-1.5">
    The load balancer inspects requests to HTTP routes with the OWASP Core Rule Set before they reach the backends.
    In detect mode it logs what matches; in block mode it refuses it.
    <a href="#/docs/routes/the-firewall" class="text-link hover:underline">How it works</a>
  </p>
</header>

{#if error}
  <Alert>{error}</Alert>
{:else if !routes}
  <Loading />
{:else}
  {#if settings}
    <section class="mb-8" aria-labelledby="fw-default-title">
      <div class="flex items-baseline justify-between gap-3 mb-3">
        <h2 class="section-title" id="fw-default-title">Default</h2>
        {#if manage}<Button size="sm" variant="ghost" onclick={() => (editing = {})}><Pencil /> Change</Button>{/if}
      </div>
      <div class="riveted px-4 sm:px-6 py-4 text-sm space-y-1" data-testid="firewall-default">
        <p>
          <span class="font-medium capitalize {modeClass[def.mode ?? 'off']}">{def.mode ?? "off"}</span>
          {#if def.mode !== "off"}<span class="text-muted-foreground">· paranoia {def.paranoia || 1} · {bytes(def.body_limit || 128 << 10)} of a body inspected</span>{/if}
        </p>
        <p class="text-muted-foreground">
          {#if def.mode === "off"}Routes that don't set their own aren't inspected.{:else}For every HTTP route that doesn't set its own, apps' routes included. Docktrine's own routes start off.{/if}
        </p>
        {#if settings.firewall_suggestion}<p class="text-muted-foreground">Body limit suggested for the gateway: {settings.firewall_suggestion.reason}.</p>{/if}
      </div>
    </section>

    <section class="mb-8" aria-labelledby="fw-routes-title">
      <h2 class="section-title mb-3" id="fw-routes-title">Routes</h2>
      {#if !http.length}
        <p class="text-sm text-muted-foreground">No HTTP routes yet.</p>
      {:else}
        <div class="riveted overflow-x-auto">
          <table class="w-full text-[13px]" data-testid="firewall-routes">
            <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
              <tr class="border-b">
                <th class="font-medium px-4 py-2.5">Route</th>
                <th class="font-medium px-3 py-2.5">Mode</th>
                <th class="font-medium px-3 py-2.5">Settings</th>
                <th class="font-medium px-3 py-2.5 text-right">Events 24h</th>
                <th class="px-3 py-2.5"><span class="sr-only">Change</span></th>
              </tr>
            </thead>
            <tbody>
              {#each http as r (r.id)}
                {@const fw = effective(r, def)}
                {@const c = counts.get(String(r.id))}
                <tr class="border-b last:border-0" data-testid="firewall-route" data-route={r.name}>
                  <td class="px-4 py-2">
                    <a href="#/routes/{r.id}" class="text-link hover:underline">{r.name}</a>
                    <span class="block text-[12px] text-muted-foreground">{sourceLabel[r.source] ?? r.source}{r.app ? ` · ${r.app}/${r.env}` : ""}</span>
                  </td>
                  <td class="px-3 py-2 whitespace-nowrap">
                    <span class="font-medium capitalize {modeClass[fw.mode]}" data-testid="mode">{fw.mode}</span>
                    {#if followsDefault(r)}<span class="block text-[12px] text-muted-foreground">{r.source === "system" ? "Docktrine's own: off" : "the default"}</span>{/if}
                  </td>
                  <td class="px-3 py-2 text-muted-foreground">{fw.mode === "off" ? "" : describe(fw).split(", ").slice(1).join(", ")}</td>
                  <td class="px-3 py-2 text-right tabular-nums">
                    {#if c}<a class="text-link hover:underline" href="#/firewall?{writeQuery({ ...filter, route: r.id, by: '' })}">{c.events.toLocaleString()}</a>{#if c.blocked}<span class="text-destructive">&nbsp;· {c.blocked.toLocaleString()} blocked</span>{/if}{:else}<span class="text-muted-foreground">0</span>{/if}
                  </td>
                  <td class="px-3 py-2 text-right whitespace-nowrap">
                    {#if manage && settable(r)}
                      <Button size="sm" variant="ghost" onclick={() => (editing = { route: r })} aria-label="Change the firewall of {r.name}"><Pencil /> Change</Button>
                    {:else if r.source === "generated"}
                      <span class="text-[12px] text-muted-foreground" title="Set in the app's docktrine.yaml (http.firewall), applied on deploy">from deploys</span>
                    {/if}
                  </td>
                </tr>
              {/each}
            </tbody>
          </table>
        </div>
      {/if}
    </section>
  {/if}

  <PatchSet {manage} />

  <FindingsOverview />

  <section aria-labelledby="fw-events-title">
    <h2 class="section-title mb-3" id="fw-events-title">Events</h2>
    <EventLog {filter} {onfilter} {routes} {manage} onchange={load} />
    {#if settings}
      <p class="text-[13px] text-muted-foreground mt-3">Kept {settings.firewall_events.days ?? 14} days, or the last {(settings.firewall_events.events ?? 100_000).toLocaleString()} events, whichever is fewer.</p>
    {/if}
  </section>
{/if}

{#if settings && routes}
  <FirewallForm open={!!editing} route={editing?.route} {settings} {routes} onclose={() => (editing = null)} onsaved={() => { editing = null; load(); }} />
{/if}
