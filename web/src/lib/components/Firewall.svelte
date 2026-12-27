<script lang="ts">
  // The Firewall page: #/firewall (the default and each HTTP route's mode),
  // #/firewall/events[?filters], #/firewall/suggestions[?route=&item=],
  // #/firewall/patches, #/firewall/local-patches,
  // #/firewall/bans and #/firewall/images.
  // Changes go through FirewallForm, which checks them first. Without
  // routes.view, only the events of one's apps, and the virtual patches.
  import { onMount } from "svelte";
  import { api, ApiError, type LBRoute, type LBSettings, type RouteSuggestions, type WAFEventCount } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import Readout from "./ui/Readout.svelte";
  import Summary from "./ui/Summary.svelte";
  import { Pencil, FileCode, Gauge } from "lucide-svelte";
  import Bans from "./firewall/Bans.svelte";
  import EventLog from "./firewall/EventLog.svelte";
  import Suggestions from "./firewall/Suggestions.svelte";
  import { likely, loadAll, reload, type Loaded } from "./firewall/suggestions";
  import LimitsForm from "./firewall/LimitsForm.svelte";
  import ProxiesForm from "./firewall/ProxiesForm.svelte";
  import { MODE_TEXT, describeLimit } from "./firewall/limits";
  import FirewallForm from "./firewall/FirewallForm.svelte";
  import ModeBadge from "./firewall/ModeBadge.svelte";
  import LocalPatches from "./firewall/LocalPatches.svelte";
  import PatchSet from "./firewall/PatchSet.svelte";
  import AppIcon from "./ui/AppIcon.svelte";
  import FindingsOverview from "./findings/Overview.svelte";
  import { effective, followsDefault, inspectable, settable, readQuery, writeQuery, bytes, type PageFilter } from "./firewall/util";
  import { sourceLabel, count } from "./routes/util";
  import Cell from "./ui/Cell.svelte";
  import Empty from "./ui/Empty.svelte";
  import PageHeader from "./ui/PageHeader.svelte";
  import Section from "./ui/Section.svelte";
  import Setting from "./ui/Setting.svelte";
  import Table from "./ui/Table.svelte";
  import Tabs from "./ui/Tabs.svelte";
  import type { Column } from "./ui/table";

  let { tab, query = "" }: { tab?: string; query?: string } = $props();

  let routes = $state<LBRoute[] | null>(null);
  let settings = $state<LBSettings | null>(null);
  // Per route over the last 24 hours: all events, and those blocked
  let counts = $state<Map<string, WAFEventCount>>(new Map());
  let wouldBlock = $state<Map<string, number>>(new Map());
  let error = $state<string | null>(null);
  // What may be the apps' own requests, of every route
  let suggested = $state<Loaded | null>(null);
  let suggestError = $state<string | null>(null);
  let view = $derived($canEverywhere("routes.view"));
  let manage = $derived($canEverywhere("routes.manage"));
  // The form: the default (null route) or a route
  let editing = $state<{ route?: LBRoute } | null>(null);

  // The rate limits' form, and the trusted proxies'
  let limiting = $state<LBRoute | null>(null);
  let proxies = $state(false);

  // Old links (#/firewall?route=…) are the events'
  const EVENT_KEYS = ["route", "rule", "client", "action", "window", "by"];
  let active = $derived(
    tab === "events" || tab === "suggestions" || tab === "images" || tab === "patches" || (tab === "bans" || tab === "local-patches") && view ? tab
    : !tab && [...new URLSearchParams(query).keys()].some((k) => EVENT_KEYS.includes(k)) ? "events"
    // The overview is all about the routes
    : view ? "" : "events",
  );

  let filter = $derived(readQuery(active === "events" ? query : ""));
  let http = $derived((routes ?? []).filter(inspectable));
  let def = $derived(settings?.firewall ?? { mode: "off" as const });
  let modes = $derived(http.map((r) => effective(r, def).mode));
  let total = $derived([...counts.values()].reduce((a, c) => ({ events: a.events + c.events, blocked: a.blocked + c.blocked }), { events: 0, blocked: 0 }));
  let tabs = $derived([
    ...(view ? [{ id: "", label: "Overview", href: "#/firewall" }] : []),
    { id: "events", label: "Events", href: "#/firewall/events", count: total.events ? count(total.events) : undefined },
    { id: "suggestions", label: "Suggestions", href: "#/firewall/suggestions", count: likely(suggested) },
    { id: "patches", label: "Virtual patches", href: "#/firewall/patches" },
    // The whole gateway's
    ...(view ? [{ id: "local-patches", label: "Local patches", href: "#/firewall/local-patches" }, { id: "bans", label: "Bans", href: "#/firewall/bans" }] : []),
    { id: "images", label: "Vulnerable images", href: "#/firewall/images" },
  ]);
  let would = $derived([...wouldBlock.values()].reduce((a, n) => a + n, 0));
  let busiest = $derived(Math.max(1, ...[...counts.values()].map((c) => c.events)));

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
      const [all, w] = await Promise.all([api.firewall.counts("route", { since }, 1000), api.firewall.counts("route", { since, action: "would_block" }, 1000)]);
      counts = new Map(all.groups.map((g) => [g.key, g]));
      wouldBlock = new Map(w.groups.map((g) => [g.key, g.events]));
    } catch {
      counts = new Map();
      wouldBlock = new Map();
    }
  }

  // As the page opens and after a change, not with the counts: judging isn't
  // free
  let asked = 0;
  async function loadSuggested(only?: RouteSuggestions) {
    const n = ++asked;
    try {
      const l = only && suggested ? await reload(api.firewall, suggested, only) : await loadAll(api.firewall);
      if (n === asked) [suggested, suggestError] = [l, null];
    } catch (e) {
      if (n === asked) suggestError = e instanceof ApiError ? e.message : "Couldn't load the suggestions";
    }
  }
  // A mode or an exclusion changes both, of one route or all of them
  function changed(only?: RouteSuggestions) {
    load();
    loadSuggested(only);
  }

  onMount(() => {
    changed();
    // As often as Docktrine reads the gateway
    const t = setInterval(() => !document.hidden && loadCounts(), 10_000);
    return () => clearInterval(t);
  });

  function onfilter(f: PageFilter) {
    const q = writeQuery(f);
    location.hash = q ? `#/firewall/events?${q}` : "#/firewall/events";
  }
  const events = (f: PageFilter) => `#/firewall/events?${writeQuery({ window: "24h", by: "", ...f })}`;

  const defaultText: Record<string, string> = {
    off: "Routes that don't set their own aren't inspected.",
    detect: "Every HTTP route that doesn't set its own logs what matches, and lets it through.",
    block: "Every HTTP route that doesn't set its own refuses what matches with a 403.",
  };

  const columns: Column[] = [
    { id: "route", label: "Route" },
    { id: "mode", label: "Mode", card: "corner" },
    { id: "settings", label: "Settings" },
    { id: "limits", label: "Rate limits" },
    { id: "day", label: "Last 24 hours" },
    { id: "actions", label: "Change", quiet: true },
  ];
</script>

<PageHeader title="Firewall">
  The load balancer checks requests to HTTP routes against the OWASP Core Rule Set and Docktrine's virtual patches before they reach the backends.
  <a href="#/docs/routes/the-firewall" class="text-link hover:underline whitespace-nowrap">How it works</a>
</PageHeader>

{#if error}
  <Alert>{error}</Alert>
{:else if !routes}
  <Loading />
{:else}
  {#if settings}
    <!-- Today at a glance; each one opens what it counts -->
    <Summary class="mb-6" data-testid="firewall-summary">
      <Readout id="blocked" label="Blocked · 24h" value={count(total.blocked)} href={events({ action: "blocked" })} tone={total.blocked ? "text-destructive" : ""} />
      <Readout id="would-block" label="Would block · 24h" value={count(would)} href={events({ action: "would_block" })} tone={would ? "text-warning" : ""} />
      <Readout id="blocking" label="Routes blocking" value={count(modes.filter((m) => m === "block").length)} of="of {http.length}" />
      <Readout id="off" label="Routes not inspected" value={count(modes.filter((m) => m === "off").length)} of="of {http.length}" />
    </Summary>
  {/if}

  <Tabs {tabs} {active} label="Firewall" />

  {#if active === "events"}
    <section aria-label="Events">
      <EventLog {filter} {onfilter} {routes} {manage} onchange={() => changed()} />
      {#if settings}
        <p class="text-[13px] text-muted-foreground mt-3">Kept {settings.firewall_events.days ?? 14} days, or the last {(settings.firewall_events.events ?? 100_000).toLocaleString()} events, whichever is fewer.</p>
      {/if}
    </section>
  {:else if active === "suggestions"}
    {#if suggestError}
      <Alert>{suggestError}</Alert>
    {:else}
      <Suggestions loaded={suggested} {routes} base="#/firewall/suggestions" {query} off={!!settings && modes.every((m) => m === "off")} onchange={changed} />
    {/if}
  {:else if active === "bans" && settings}
    <Bans {settings} {manage} onchange={load} />
  {:else if active === "patches"}
    <PatchSet {manage} />
  {:else if active === "local-patches"}
    <LocalPatches {manage} />
  {:else if active === "images"}
    <FindingsOverview />
  {:else}
    <div class="space-y-8">
      {#if settings}
        <div class="space-y-4">
          <Setting title="Default for HTTP routes" data-testid="firewall-default">
            {#snippet badge()}<ModeBadge mode={def.mode ?? "off"} />{/snippet}
            <p>
              {defaultText[def.mode ?? "off"]}
              {#if def.mode !== "off"}Paranoia {def.paranoia || 1}, the first {bytes(def.body_limit || 128 << 10)} of a body inspected.{/if}
              Docktrine's own routes start off.
            </p>
            {#if settings.firewall_suggestion && def.body_limit !== settings.firewall_suggestion.bytes}
              <p>This gateway can inspect more of a body: {settings.firewall_suggestion.reason}.</p>
            {/if}
            {#snippet action()}{#if manage}<Button size="sm" variant="outline" onclick={() => (editing = {})}><Pencil /> Change</Button>{/if}{/snippet}
          </Setting>
          <Setting title="Trusted proxies" data-testid="trusted-proxies">
            <p>
              {#if settings.trusted_proxies?.length}Visitors who come through <span class="font-mono break-words">{settings.trusted_proxies.join(", ")}</span> are told apart by X-Forwarded-For.
              {:else}None: a visitor is whoever connects to the gateway. With a CDN in front of it, list the CDN's addresses, or its visitors share one rate limit.{/if}
            </p>
            {#snippet action()}{#if manage}<Button size="sm" variant="outline" onclick={() => (proxies = true)} aria-label="Change the trusted proxies"><Pencil /> Change</Button>{/if}{/snippet}
          </Setting>
        </div>

        <Section title="Routes">
          {#if !http.length}
            <Empty>No HTTP routes yet.</Empty>
          {:else}
            <Table {columns} data-testid="firewall-routes">
              {#each http as r (r.id)}
                {@const fw = effective(r, def)}
                {@const c = counts.get(String(r.id))}
                {@const w = wouldBlock.get(String(r.id)) ?? 0}
                <tr data-testid="firewall-route" data-route={r.name}>
                  <Cell col="route">
                    <a href="#/routes/{r.id}" class="font-medium hover:text-link hover:underline"><AppIcon app={r.app ? `${r.app}/${r.env}` : r.name} class="inline size-4 -mt-0.5 mr-1.5 text-brass" />{r.name}</a>
                    <span class="block text-[12px] text-muted-foreground">{r.app ? `${r.app}/${r.env}` : sourceLabel[r.source] ?? r.source}</span>
                  </Cell>
                  <Cell col="mode" class="whitespace-nowrap">
                    <ModeBadge mode={fw.mode} />
                    {#if followsDefault(r)}<span class="ml-1.5 text-[12px] text-muted-foreground">{r.source === "system" ? "Docktrine's own" : "default"}</span>{/if}
                  </Cell>
                  <Cell col="settings" class="text-muted-foreground">
                    {#if fw.mode !== "off"}
                      Paranoia {fw.paranoia} · {bytes(fw.body_limit)}
                      {#if fw.exclusions?.length}<span class="whitespace-nowrap"> · {fw.exclusions.length} rule{fw.exclusions.length === 1 ? "" : "s"} off</span>{/if}
                      {#if fw.patches_off?.length}<span class="whitespace-nowrap"> · {fw.patches_off.length} patch{fw.patches_off.length === 1 ? "" : "es"} off</span>{/if}
                    {/if}
                  </Cell>
                  <Cell col="limits" class="text-muted-foreground" data-testid="route-limits">
                    {#each r.options.rate_limits ?? [] as l}
                      <span class="block whitespace-nowrap {l.mode === 'off' ? 'line-through' : ''}" title={l.mode === "off" ? "Off" : `More is ${MODE_TEXT[l.mode]}`}>{describeLimit(l)}{l.mode === "detect" ? " (log)" : ""}</span>
                    {:else}none{/each}
                  </Cell>
                  <Cell col="day">
                    {#if c}
                      <a class="group flex items-center gap-2.5" href={events({ route: r.id })} title="{c.events} events: {c.blocked} blocked, {w} would have been">
                        <span class="h-1.5 w-24 shrink-0 rounded-full bg-muted overflow-hidden flex" aria-hidden="true">
                          <span class="h-full bg-destructive/80" style="width:{(c.blocked / busiest) * 100}%"></span>
                          <span class="h-full bg-warning/80" style="width:{(w / busiest) * 100}%"></span>
                        </span>
                        <span class="tabular-nums group-hover:underline">
                          {#if c.blocked}<span class="text-destructive">{count(c.blocked)} blocked</span>{/if}{#if c.blocked && w}<span class="text-muted-foreground">,{" "}</span>{/if}{#if w}<span class="text-warning">{count(w)} would block</span>{/if}{#if !c.blocked && !w}{count(c.events)} logged{/if}
                        </span>
                      </a>
                    {:else}
                      <span class="text-muted-foreground">{fw.mode === "off" ? "not inspected" : "nothing caught"}</span>
                    {/if}
                  </Cell>
                  <Cell col="actions" class="whitespace-nowrap">
                    <div class="row-actions">
                      {#if manage && settable(r)}
                        <Button size="sm" variant="ghost" onclick={() => (limiting = r)} aria-label="Change the rate limits of {r.name}"><Gauge /> Limits</Button>
                        <Button size="sm" variant="ghost" onclick={() => (editing = { route: r })} aria-label="Change the firewall of {r.name}"><Pencil /> Change</Button>
                      {:else if r.source === "generated"}
                        <span class="inline-flex items-center gap-1 text-[12px] text-muted-foreground" title="Set in the app's docktrine.yaml (http.firewall and http.rate_limits), applied on deploy"><FileCode class="size-3.5" /> docktrine.yaml</span>
                      {/if}
                    </div>
                  </Cell>
                </tr>
              {/each}
            </Table>
          {/if}
        </Section>
      {/if}
    </div>
  {/if}
{/if}

{#if settings && routes}
  <FirewallForm open={!!editing} route={editing?.route} {settings} {routes} onclose={() => (editing = null)} onsaved={() => { editing = null; changed(); }} />
  <LimitsForm open={!!limiting} route={limiting ?? undefined} {settings} onclose={() => (limiting = null)} onsaved={() => { limiting = null; load(); }} />
  <ProxiesForm open={proxies} {settings} onclose={() => (proxies = false)} onsaved={() => { proxies = false; load(); }} />
{/if}
