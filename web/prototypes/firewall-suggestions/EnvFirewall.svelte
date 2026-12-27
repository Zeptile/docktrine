<script lang="ts">
  // An environment's Firewall tab: what its route runs, and its suggestions
  import type { EnvironmentDetail } from "$lib/api";
  import ModeBadge from "$lib/components/firewall/ModeBadge.svelte";
  import { bytes, HANDLER_DEFAULTS } from "$lib/components/firewall/util";
  import Button from "$lib/components/ui/Button.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Suggestions from "./Suggestions.svelte";
  import type { Loaded } from "./suggestions";

  let { firewall: f, loaded, base, query, file, onchange }: { firewall: NonNullable<EnvironmentDetail["firewall"]>; loaded: Loaded | null; base: string; query?: string; file: boolean; onchange: () => void } = $props();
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
  <Suggestions one {loaded} {base} {query} {file} off={mode === "off"} {onchange} />
</div>
