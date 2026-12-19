<script lang="ts">
  // A route's firewall on its page: what it runs, a way to change it, and
  // its own events.
  import type { LBRoute, LBSettings } from "$lib/api";
  import Button from "../ui/Button.svelte";
  import { Pencil } from "lucide-svelte";
  import EventLog from "./EventLog.svelte";
  import FirewallForm from "./FirewallForm.svelte";
  import { describe, effective, followsDefault, settable, type PageFilter } from "./util";

  let { route, settings, routes, manage, onchange }: {
    route: LBRoute;
    // Without routes.view there are none: what the route sets is all we know
    settings: LBSettings | null;
    routes: LBRoute[];
    manage: boolean;
    onchange: () => void;
  } = $props();

  let editing = $state(false);
  let filter = $state<PageFilter>({ window: "24h", by: "" });
  let fw = $derived(settings ? effective(route, settings.firewall ?? {}) : null);
</script>

<section class="mt-8" aria-labelledby="firewall-title">
  <div class="flex items-baseline justify-between gap-3 mb-3">
    <h2 class="section-title" id="firewall-title">Firewall</h2>
    {#if manage && settings && settable(route)}<Button size="sm" variant="ghost" onclick={() => (editing = true)}><Pencil /> Change</Button>{/if}
  </div>
  <p class="text-sm mb-4" data-testid="route-firewall">
    {#if fw}
      <span class="font-medium">{fw.mode === "off" ? "Off" : describe(fw).replace(/^./, (c) => c.toUpperCase())}</span>
      <span class="text-muted-foreground">
        {#if route.source === "generated"}· {followsDefault(route) ? "follows the default: the app's docktrine.yaml can set it (http.firewall)." : "set in the app's docktrine.yaml (http.firewall), applied on deploy."}
        {:else if followsDefault(route)}· {route.source === "system" ? "Docktrine's own routes start off." : "follows the default."}
        {/if}
      </span>
    {:else}
      {route.firewall?.mode ? describe(route.firewall) : "Follows the load balancer's default."}
    {/if}
    <a href="#/firewall?route={route.id}" class="text-link hover:underline ml-1">All the firewall's events</a>
  </p>
  <EventLog {filter} onfilter={(f) => (filter = f)} {routes} fixedRoute={route.id} />
</section>

{#if manage && settings && settable(route)}
  <FirewallForm open={editing} {route} {settings} {routes} onclose={() => (editing = false)} onsaved={() => { editing = false; onchange(); }} />
{/if}
