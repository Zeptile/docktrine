<script lang="ts">
  // An environment's Firewall tab: what its route runs, and its suggestions
  import type { EnvironmentDetail } from "$lib/api";
  import Button from "../ui/Button.svelte";
  import Setting from "../ui/Setting.svelte";
  import ModeBadge from "./ModeBadge.svelte";
  import Suggestions from "./Suggestions.svelte";
  import type { Loaded } from "./suggestions";
  import { bytes, HANDLER_DEFAULTS } from "./util";

  let { firewall: f, loaded, base, query, onchange }: { firewall: NonNullable<EnvironmentDetail["firewall"]>; loaded: Loaded | null; base: string; query?: string; onchange: () => void } = $props();
  let mode = $derived(f.firewall.mode ?? "off");
  let excluded = $derived(f.firewall.exclusions?.length ?? 0);
</script>

<div class="space-y-8">
  <Setting title="Firewall" data-testid="env-firewall-setting">
    {#snippet badge()}<ModeBadge {mode} />{/snippet}
    <p>
      {#if mode !== "off"}Paranoia {f.firewall.paranoia ?? HANDLER_DEFAULTS.paranoia}, the first {bytes(f.firewall.body_limit ?? HANDLER_DEFAULTS.body_limit)} of a body inspected{excluded ? `, ${excluded} rule${excluded === 1 ? "" : "s"} off` : ""}.{/if}
      {f.from === "docktrine.yaml" ? "Set in docktrine.yaml (http.firewall), applied on deploy." : "Follows the load balancer's default; docktrine.yaml can set its own (http.firewall)."}
    </p>
    {#snippet action()}{#if mode !== "off"}<Button size="sm" variant="outline" href="#/firewall/events?route={f.route_id}">Events</Button>{/if}{/snippet}
  </Setting>
  <Suggestions one {loaded} {base} {query} off={mode === "off"} {onchange} />
</div>
