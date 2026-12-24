<script lang="ts">
  // Every node once: how it stands on the network, and whether its apps are
  // isolated. What can be done to one is in its drawer.
  import { bytes, timeAgo } from "$lib/format";
  import { light, nodeHref, tone, type NodeRow } from "./util";
  import { ChevronRight, Lock, LockOpen } from "lucide-svelte";
  import Cell from "../ui/Cell.svelte";
  import Table from "../ui/Table.svelte";
  import type { Column } from "../ui/table";

  // on: the network is
  let { rows, on }: { rows: NodeRow[]; on: boolean } = $props();

  let columns = $derived<Column[]>([
    { id: "node", label: "Node" },
    ...(on
      ? [
          { id: "status", label: "Status", card: "corner" as const },
          { id: "from", label: "Connects from", wide: true },
          { id: "traffic", label: "Received / sent" },
        ]
      : []),
    { id: "apps", label: "Apps" },
    { id: "open", label: "Open", quiet: true, card: "hide" },
  ]);
</script>

<Table {columns} data-testid="nodes">
  {#each rows as r (r.name)}
    {@const m = r.member}
    <!-- The name's link covers the row -->
    <tr class="group relative" data-node={r.name}>
      <Cell col="node">
        <a href={nodeHref(r.name)} class="font-medium group-hover:text-link after:absolute after:inset-0">{r.name}</a>
        {#if m}<span class="block font-mono text-[12px] text-muted-foreground">{m.address}</span>{/if}
      </Cell>
      {#if on}
        <Cell col="status" data-testid="status">
          {#if m}
            <span class="inline-flex items-center gap-2">
              <span class="light {light(m.status)}"></span>
              <span class={tone(m.status)}>{m.status}</span>
            </span>
            <span class="block text-[12px] text-muted-foreground whitespace-nowrap">
              {m.last_handshake_at ? timeAgo(m.last_handshake_at) : "never seen"}{#if m.intermittent && m.status !== "asleep"}, intermittent{/if}
            </span>
            {#if m.rotation}<span class="block text-[12px] text-warning" data-testid="rotation">key rotation {m.rotation}</span>{/if}
            {#if m.rotation_error}<span class="block text-[12px] text-destructive" data-testid="rotation-error">last key rotation failed</span>{/if}
          {:else}
            <span class="text-muted-foreground">not on the network</span>
          {/if}
        </Cell>
        <Cell col="from" class="font-mono text-muted-foreground">{m?.endpoint}</Cell>
        <Cell col="traffic" class="whitespace-nowrap tabular-nums text-muted-foreground">{#if m}{bytes(m.rx_bytes)} / {bytes(m.tx_bytes)}{/if}</Cell>
      {/if}
      <Cell col="apps" data-testid="isolation-state">{@render isolation(r)}</Cell>
      <Cell col="open" class="w-8"><ChevronRight class="size-4 text-muted-foreground group-hover:text-foreground" aria-hidden="true" /></Cell>
    </tr>
  {/each}
</Table>

{#snippet isolation(r: NodeRow)}
  {#if r.server?.isolated}
    <span class="inline-flex items-center gap-1.5 whitespace-nowrap"><Lock class="size-3.5 text-success" aria-hidden="true" />isolated</span>
  {:else if r.server}
    <span class="inline-flex items-center gap-1.5 whitespace-nowrap text-warning"><LockOpen class="size-3.5" aria-hidden="true" />open to each other</span>
  {/if}
{/snippet}
