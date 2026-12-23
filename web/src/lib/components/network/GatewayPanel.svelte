<script lang="ts">
  // The hub every node dials in to, and Docktrine's own place on the network.
  import type { NetworkView } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import Alert from "../ui/Alert.svelte";
  import { light, statusHelp, tone } from "./util";

  let { view }: { view: NetworkView } = $props();
  let n = $derived(view.network!);
  let hub = $derived(view.hub);
  let gateway = $derived(view.members.find((m) => m.kind === "gateway"));
  let docktrine = $derived(view.members.find((m) => m.kind === "docktrine"));
  let running = $derived(hub?.state === "running" && !hub.error);
</script>

<div class="riveted" data-testid="gateway">
  <div class="grid lg:grid-cols-[minmax(0,1fr)_auto] lg:divide-x">
    <div class="px-5 sm:px-6 py-4 min-w-0">
      <p class="flex flex-wrap items-center gap-x-2.5 gap-y-1" data-testid="hub-state">
        <span class="light {running ? (hub?.in_sync ? 'light-live' : 'light-deploying') : 'light-failed'}"></span>
        <span class="font-semibold">Gateway</span>
        {#if gateway}<span class="font-mono text-[13px] text-muted-foreground">{gateway.address}</span>{/if}
        <span class="text-sm {running ? (hub?.in_sync ? 'text-success' : 'text-warning') : 'text-destructive'}">
          {!hub ? "unknown" : hub.state !== "running" ? hub.state : hub.error ? "failing" : hub.in_sync ? "running" : "running, latest changes not applied yet"}
        </span>
      </p>
      <p class="text-[13px] text-muted-foreground mt-1.5 break-words">
        Nodes and devices dial in at <span class="font-mono text-foreground">{n.endpoint}:{n.listen_port}/udp</span>
      </p>
      <p class="text-[13px] text-muted-foreground mt-0.5">
        Range <span class="font-mono">{n.cidr}</span> · MTU {n.mtu} · keepalive {n.keepalive} s{hub?.mode ? ` · ${hub.mode}` : ""}
      </p>
    </div>
    {#if docktrine}
      <div class="px-5 sm:px-6 py-4 border-t lg:border-t-0 lg:min-w-64" data-testid="docktrine-member">
        <p class="flex flex-wrap items-center gap-x-2.5 gap-y-1">
          <span class="light {light(docktrine.status)}"></span>
          <span class="font-semibold">Docktrine</span>
          <span class="font-mono text-[13px] text-muted-foreground">{docktrine.address}</span>
          <span class="text-sm {tone(docktrine.status)}" title={statusHelp[docktrine.status]}>{docktrine.status}</span>
        </p>
        <p class="text-[13px] text-muted-foreground mt-1.5">
          {docktrine.last_handshake_at ? `Last handshake ${timeAgo(docktrine.last_handshake_at)}` : "No handshake yet"}
        </p>
      </div>
    {/if}
  </div>
  {#if hub?.error || hub?.warnings?.length || view.firewall?.length}
    <div class="border-t px-5 sm:px-6 py-3.5 space-y-2 text-[13px]">
      {#if hub?.error}<Alert kind="error">{hub.error}</Alert>{/if}
      {#each hub?.warnings ?? [] as w}<p class="text-warning">{w}</p>{/each}
      {#if view.firewall?.length}
        <p class="text-muted-foreground">
          The gateway's firewall must let {n.listen_port}/udp in: <code class="font-mono break-words">{view.firewall[0]}</code>
        </p>
      {/if}
    </div>
  {/if}
</div>
