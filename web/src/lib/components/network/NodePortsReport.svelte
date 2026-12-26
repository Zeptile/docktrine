<script lang="ts">
  // Which containers open the node's own ports, and the docktrine.yaml
  // lines that would declare it.
  import type { NodePortConnection, NodePortsReport } from "$lib/api";
  import { ref } from "../links/util";
  import AppIcon from "../ui/AppIcon.svelte";
  import Cell from "../ui/Cell.svelte";
  import Table from "../ui/Table.svelte";

  let { report: r, onclose }: { report: NodePortsReport; onclose: () => void } = $props();

  const open = {
    declared: "declared",
    resolver: "the node's DNS: stays open",
    load_balancer: "the load balancer: stays open",
    own_network: "on Docktrine's own network: stays open",
  };

  function note(c: NodePortConnection) {
    if (c.open) return open[c.open];
    if (c.metadata) return "a cloud's metadata address: it can't be declared";
    if (c.published_by) return `published by ${c.published_by}: use its name instead`;
    if (c.environment) return "";
    if (c.own) return "Docktrine's own";
    return c.client ? "no running container has this address" : "not an app's container";
  }
  const envHref = (r: { app: string; environment: string }) => `#/apps/${encodeURIComponent(r.app)}/${encodeURIComponent(r.environment)}`;
</script>

<div class="rounded-md bg-plate px-4 py-3.5 text-[13px] space-y-3" data-testid="node-ports-report">
  <div class="flex flex-wrap items-baseline justify-between gap-2">
    <p class="font-medium">
      {#if r.seconds === 0}
        Connections couldn't be sampled
      {:else if r.connections.length === 0}
        No container connected to the node itself in {r.seconds} s
      {:else}
        {r.connections.length} connection{r.connections.length === 1 ? "" : "s"} to the node itself in {r.seconds} s
      {/if}
    </p>
    <button class="text-muted-foreground hover:text-foreground" onclick={onclose}>Close</button>
  </div>
  {#if r.connections.length}
    <div class="-mx-4">
      <Table bare columns={[{ id: "from", label: "From" }, { id: "port", label: "Port" }, { id: "at", label: "At" }, { id: "note", label: "Note" }]}>
        {#each r.connections as c}
          <tr>
            <Cell col="from">
              {#if c.environment}
                <a href={envHref(c.environment)} class="inline-flex items-start gap-1.5 hover:underline"><AppIcon app={ref(c.environment)} class="size-4 mt-px text-brass" />{ref(c.environment)}</a>
              {:else}
                <span class="font-mono [overflow-wrap:anywhere]">{c.client || c.containers.join(", ")}</span>
              {/if}
            </Cell>
            <Cell col="port" class="font-mono">{c.port}/{c.protocol}</Cell>
            <Cell col="at" class="font-mono text-muted-foreground [overflow-wrap:anywhere]">{c.addresses.join(", ")}</Cell>
            <Cell col="note" class="{!c.open && (c.published_by || c.client || c.metadata) ? 'text-warning' : 'text-muted-foreground'} [overflow-wrap:anywhere]">
              {#if c.refused}<span class="font-medium text-destructive">refused</span>{note(c) ? ": " : ""}{/if}{note(c)}
            </Cell>
          </tr>
        {/each}
      </Table>
    </div>
  {/if}
  {#if r.manifest.length}
    <div>
      <p class="text-muted-foreground mb-1.5">What keeps them open, in each docktrine.yaml:</p>
      <div class="grid gap-2">
        {#each r.manifest as m}
          <div class="min-w-0">
            <p class="font-medium">{ref(m.environment)}</p>
            <pre class="mt-1 font-mono text-[12px] bg-card border rounded-md px-3 py-2 overflow-x-auto">{m.yaml}</pre>
          </div>
        {/each}
      </div>
    </div>
  {/if}
  {#each r.left_out as l}
    <p data-testid="left-out">
      Docktrine is on <span class="font-mono">{l.network}</span>, so closing the ports leaves that network out{#if l.containers.length}, and with it <span class="font-mono [overflow-wrap:anywhere]">{l.containers.join(", ")}</span>{/if}.
    </p>
  {/each}
  {#if r.host_network.length}
    <p data-testid="host-network">On the host's network, so they reach every port and aren't listed: <span class="font-mono [overflow-wrap:anywhere]">{r.host_network.join(", ")}</span></p>
  {/if}
  {#each r.warnings as w}<p class="text-warning [overflow-wrap:anywhere]">{w}</p>{/each}
</div>
