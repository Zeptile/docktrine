<script lang="ts">
  // A route's firewall on its page: what it runs, a way to change it, and
  // its own events.
  import type { LBRoute, LBSettings } from "$lib/api";
  import Button from "../ui/Button.svelte";
  import { Pencil, X } from "lucide-svelte";
  import type { FirewallExclusion } from "$lib/api";
  import EventLog from "./EventLog.svelte";
  import ExclusionForm from "./ExclusionForm.svelte";
  import FirewallForm from "./FirewallForm.svelte";
  import LimitsForm from "./LimitsForm.svelte";
  import { MODE_TEXT, describeLimit } from "./limits";
  import ModeBadge from "./ModeBadge.svelte";
  import { bytes, describe, effective, followsDefault, settable, type PageFilter } from "./util";

  let { route, settings, routes, manage, onchange }: {
    route: LBRoute;
    // Without routes.view there are none: what the route sets is all we know
    settings: LBSettings | null;
    routes: LBRoute[];
    manage: boolean;
    onchange: () => void;
  } = $props();

  let editing = $state(false);
  let limiting = $state(false);
  let limits = $derived(route.options.rate_limits ?? []);
  // The exclusion being removed
  let removing = $state<FirewallExclusion | null>(null);
  let exclusions = $derived(route.firewall?.exclusions ?? []);
  let filter = $state<PageFilter>({ window: "24h", by: "" });
  let fw = $derived(settings ? effective(route, settings.firewall ?? {}) : null);
</script>

<section class="mt-8" aria-labelledby="firewall-title">
  <h2 class="section-title mb-3" id="firewall-title">Firewall</h2>
  <div class="riveted px-4 sm:px-6 py-4 mb-4 flex flex-wrap items-center gap-x-5 gap-y-3" data-testid="route-firewall">
    <div class="min-w-0 grow text-sm">
      <p class="flex flex-wrap items-center gap-2.5">
        <ModeBadge mode={fw?.mode ?? route.firewall?.mode ?? "off"} size="lg" />
        {#if fw && fw.mode !== "off"}<span class="text-muted-foreground">Paranoia {fw.paranoia} · the first {bytes(fw.body_limit)} of a body inspected</span>{/if}
      </p>
      <p class="text-[13px] text-muted-foreground mt-1.5">
        {#if !fw}{route.firewall?.mode ? describe(route.firewall) : "Follows the load balancer's default."}
        {:else if route.source === "generated"}{followsDefault(route) ? "Follows the default; the app's docktrine.yaml can set its own (http.firewall)." : "Set in the app's docktrine.yaml (http.firewall), applied on deploy."}
        {:else if followsDefault(route)}{route.source === "system" ? "Docktrine's own routes start off." : "Follows the default."}
        {:else}Set on this route; what it leaves blank follows the default.{/if}
        <a href="#/firewall/events?route={route.id}" class="text-link hover:underline ml-1 whitespace-nowrap">All its events</a>
      </p>
    </div>
    {#if manage && settings && settable(route)}<Button size="sm" variant="outline" onclick={() => (editing = true)}><Pencil /> Change</Button>{/if}
  </div>
  <div class="riveted px-4 sm:px-6 py-4 mb-4 flex flex-wrap items-center gap-x-5 gap-y-3" data-testid="route-rate-limits">
    <div class="min-w-0 grow text-sm">
      <h3 class="font-semibold">Rate limits</h3>
      {#each limits as l}
        <p class="mt-1"><span class="font-mono text-[13px]">{describeLimit(l)}</span> <span class="text-muted-foreground">{l.mode === "off" ? "(off)" : `more is ${MODE_TEXT[l.mode]}`}</span></p>
      {:else}<p class="text-[13px] text-muted-foreground mt-1">None: a visitor can make any number of requests.</p>{/each}
      {#if route.source === "generated"}<p class="text-[13px] text-muted-foreground mt-1.5">Set in the app's docktrine.yaml (http.rate_limits), applied on deploy.</p>{/if}
    </div>
    {#if manage && settings && settable(route)}<Button size="sm" variant="outline" onclick={() => (limiting = true)} aria-label="Change the rate limits"><Pencil /> Change</Button>{/if}
  </div>
  {#if exclusions.length}
    <div class="mb-4" data-testid="exclusions">
      <h3 class="label">Rules turned off</h3>
      <ul class="text-sm divide-y riveted">
        {#each exclusions as x (`${x.rule} ${x.path ?? ""}`)}
          <li class="flex items-center justify-between gap-3 px-4 py-1.5" data-testid="exclusion">
            <span>
              <a class="font-mono text-link hover:underline" href="#/firewall/events?route={route.id}&rule={x.rule}" title="This rule's events">{x.rule}</a>
              <span class="text-muted-foreground">{x.path ? "under" : "on the whole route"}</span>
              {#if x.path}<span class="font-mono">{x.path}</span>{/if}
            </span>
            {#if manage && settable(route)}
              <Button size="sm" variant="ghost" onclick={() => (removing = x)} aria-label="Turn rule {x.rule} back on"><X /> Remove</Button>
            {/if}
          </li>
        {/each}
      </ul>
    </div>
  {/if}
  <EventLog {filter} onfilter={(f) => (filter = f)} {routes} fixedRoute={route.id} manage={manage && settable(route)} {onchange} />
</section>

{#if removing}
  <ExclusionForm open {route} remove={removing} onclose={() => (removing = null)} onsaved={() => { removing = null; onchange(); }} />
{/if}

{#if manage && settings && settable(route)}
  <FirewallForm open={editing} {route} {settings} {routes} onclose={() => (editing = false)} onsaved={() => { editing = false; onchange(); }} />
  <LimitsForm open={limiting} {route} {settings} onclose={() => (limiting = false)} onsaved={() => { limiting = false; onchange(); }} />
{/if}
