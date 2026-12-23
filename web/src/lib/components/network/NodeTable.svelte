<script lang="ts">
  // Every node once: how it stands on the network, and whether its apps are
  // isolated. What can be done to one is in its drawer.
  import { bytes, timeAgo } from "$lib/format";
  import { light, nodeHref, tone, type NodeRow } from "./util";
  import { ChevronRight, Lock, LockOpen } from "lucide-svelte";

  // on: the network is
  let { rows, on }: { rows: NodeRow[]; on: boolean } = $props();
</script>

<div class="riveted relative overflow-x-auto">
  <table class="w-full text-sm" data-testid="nodes">
    <thead class="text-left text-[11px] uppercase tracking-[0.12em] text-muted-foreground">
      <tr class="border-b">
        <th class="font-medium px-4 py-2.5">Node</th>
        {#if on}
          <th class="font-medium px-3 py-2.5">Status</th>
          <th class="font-medium px-3 py-2.5 hidden lg:table-cell">Connects from</th>
          <th class="font-medium px-3 py-2.5 hidden md:table-cell">Received / sent</th>
        {/if}
        <th class="font-medium px-3 py-2.5 {on ? 'hidden sm:table-cell' : ''}">Apps</th>
        <th class="px-3 py-2.5"><span class="sr-only">Open</span></th>
      </tr>
    </thead>
    <tbody>
      {#each rows as r (r.name)}
        {@const m = r.member}
        <!-- The name's link covers the row -->
        <tr class="group relative border-b last:border-0 hover:bg-muted/40" data-node={r.name}>
          <td class="px-4 py-3">
            <a href={nodeHref(r.name)} class="font-medium group-hover:text-link after:absolute after:inset-0">{r.name}</a>
            {#if m}<span class="block font-mono text-[12.5px] text-muted-foreground">{m.address}</span>{/if}
          </td>
          {#if on}
            <td class="px-3 py-3" data-testid="status">
              {#if m}
                <span class="inline-flex items-center gap-2">
                  <span class="light {light(m.status)}"></span>
                  <span class={tone(m.status)}>{m.status}</span>
                </span>
                <span class="block text-[12.5px] text-muted-foreground whitespace-nowrap">
                  {m.last_handshake_at ? timeAgo(m.last_handshake_at) : "never seen"}{#if m.intermittent && m.status !== "asleep"}, intermittent{/if}
                </span>
                {#if m.rotation}<span class="block text-[12.5px] text-warning" data-testid="rotation">key rotation {m.rotation}</span>{/if}
                {#if m.rotation_error}<span class="block text-[12.5px] text-destructive" data-testid="rotation-error">last key rotation failed</span>{/if}
              {:else}
                <span class="text-muted-foreground">not on the network</span>
              {/if}
              <span class="sm:hidden block mt-1">{@render isolation(r)}</span>
            </td>
            <td class="px-3 py-3 font-mono text-[13px] text-muted-foreground hidden lg:table-cell">{m?.endpoint ?? ""}</td>
            <td class="px-3 py-3 tabular-nums whitespace-nowrap text-muted-foreground hidden md:table-cell">{#if m}{bytes(m.rx_bytes)} / {bytes(m.tx_bytes)}{/if}</td>
          {/if}
          <td class="px-3 py-3 {on ? 'hidden sm:table-cell' : ''}" data-testid="isolation-state">{@render isolation(r)}</td>
          <td class="px-3 py-3 w-8"><ChevronRight class="size-4 text-muted-foreground group-hover:text-foreground" aria-hidden="true" /></td>
        </tr>
      {/each}
    </tbody>
  </table>
</div>

{#snippet isolation(r: NodeRow)}
  {#if r.server?.isolated}
    <span class="inline-flex items-center gap-1.5 whitespace-nowrap"><Lock class="size-3.5 text-success" aria-hidden="true" />isolated</span>
  {:else if r.server}
    <span class="inline-flex items-center gap-1.5 whitespace-nowrap text-warning"><LockOpen class="size-3.5" aria-hidden="true" />open to each other</span>
  {/if}
{/snippet}
