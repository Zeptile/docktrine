<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type NetworkView, type NetworkMember } from "$lib/api";
  import { bytes, timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { canEverywhere } from "$lib/session";
  import Button from "./ui/Button.svelte";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import NetworkLinks from "./links/NetworkLinks.svelte";
  import Isolation from "./links/Isolation.svelte";
  import Devices from "./devices/Devices.svelte";
  import { KeyRound, LogOut, RefreshCw } from "lucide-svelte";

  // The WireGuard network: the gateway as hub, Docktrine, and the nodes.
  // Keys never reach the browser; rotating one is a button.
  let view = $state<NetworkView | null>(null);
  let error = $state<string | null>(null);
  let loading = $state(false);
  // What's running, by node name
  let busy = $state<Record<string, string>>({});
  let manage = $derived($canEverywhere("network.manage"));

  onMount(() => {
    load();
    // Handshakes and traffic move; so does a rotation that's under way
    const t = setInterval(() => load(true), 15000);
    return () => clearInterval(t);
  });

  async function load(quiet = false) {
    if (!quiet) loading = true;
    try {
      view = await api.network.get();
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the network";
    } finally {
      loading = false;
    }
  }

  function name(m: NetworkMember) {
    return m.server || (m.kind === "gateway" ? "Gateway" : "Docktrine");
  }

  function light(m: NetworkMember) {
    switch (m.status) {
      case "up":
        return "light-live";
      case "down":
        return "light-failed";
      case "asleep":
        return "light-off";
      default:
        return "light-deploying";
    }
  }

  function statusTone(m: NetworkMember) {
    return m.status === "up" ? "text-success" : m.status === "down" ? "text-destructive" : m.status === "asleep" ? "text-muted-foreground" : "text-warning";
  }

  async function rotate(m: NetworkMember) {
    const node = m.server!;
    const ok = await confirmAction({
      title: `Give ${node} a new key?`,
      message:
        m.status === "up"
          ? `${node} makes a new key and switches to it, and the gateway swaps its peer. Its address and routes stay. With no handshake on the new key within two minutes, both go back to the old one.`
          : `${node} is ${m.status}, so its agent can't be reached now. The rotation waits, and runs after its next handshake.`,
      confirmLabel: "Rotate key",
    });
    if (!ok) return;
    busy[node] = "rotating";
    try {
      const after = await api.network.rotate(node);
      toast(after.rotation === "pending" ? `${node}'s key rotates after its next handshake` : `${node} has a new key`);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "The rotation failed", "error");
    } finally {
      delete busy[node];
      load(true);
    }
  }

  async function setIntermittent(m: NetworkMember, on: boolean) {
    const node = m.server!;
    busy[node] = "saving";
    try {
      await api.network.set(node, on);
      toast(on ? `${node} is intermittent: asleep, not down, while it's away` : `${node} isn't intermittent any more`);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't save", "error");
    } finally {
      delete busy[node];
      load(true);
    }
  }

  async function leave(m: NetworkMember) {
    const node = m.server!;
    const ok = await confirmAction({
      title: `Move ${node} off the network?`,
      message: `Docktrine checks SSH at ${node}'s old address, puts its ingress and routes back, then removes its peer from the gateway and docktrine-wg from the node.`,
      confirmLabel: "Leave the network",
      danger: true,
    });
    if (!ok) return;
    busy[node] = "leaving";
    try {
      await api.network.leave(node);
      toast(`${node} left the network`);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't leave", "error");
    } finally {
      delete busy[node];
      load(true);
    }
  }
</script>

<div class="flex flex-wrap items-end justify-between gap-4 mb-6">
  <div>
    <h1 class="engraved text-[2rem] leading-none">Network</h1>
    <p class="text-muted-foreground mt-2 max-w-2xl">
      Docktrine's private WireGuard network. Nodes dial out to the gateway, so they need no open port, and can change IP or sit behind NAT.
    </p>
  </div>
  <Button variant="outline" size="sm" onclick={() => load()} aria-label="Refresh"><RefreshCw /> Refresh</Button>
</div>

{#if error}<div class="mb-4"><Alert kind="error">{error}</Alert></div>{/if}

{#if !view && loading}
  <Loading label="Loading the network" />
{:else if view && !view.enabled}
  <section class="riveted px-6 sm:px-8 py-6" data-testid="network-off">
    <p class="font-medium">The network is off.</p>
    <p class="text-sm text-muted-foreground mt-1">
      Turn it on with <code class="font-mono text-[13px]">docktrine network enable --endpoint wg.example.com</code>, a public name for the gateway.
      Nothing changes for your nodes until they join it.
    </p>
  </section>
{:else if view && view.network}
  {@const n = view.network}
  {@const hub = view.hub}
  <section class="riveted px-6 sm:px-8 py-5" data-testid="network-summary">
    <dl class="grid grid-cols-1 sm:grid-cols-2 lg:grid-cols-4 gap-x-6 gap-y-4 text-sm">
      <div>
        <dt class="text-[13px] text-muted-foreground">Range</dt>
        <dd class="font-mono text-[13px] mt-0.5">{n.cidr}</dd>
      </div>
      <div class="min-w-0">
        <dt class="text-[13px] text-muted-foreground">Gateway endpoint</dt>
        <dd class="font-mono text-[13px] mt-0.5 truncate">{n.endpoint}:{n.listen_port}/udp</dd>
      </div>
      <div>
        <dt class="text-[13px] text-muted-foreground">Gateway's agent</dt>
        <dd class="mt-0.5" data-testid="hub-state">
          {#if hub}
            <span class={hub.state === "running" && !hub.error ? "text-success" : "text-destructive"}>{hub.state}</span>{#if hub.mode}, {hub.mode}{/if}{#if hub.state === "running"}, {hub.in_sync ? "config applied" : "config not applied yet"}{/if}
          {/if}
        </dd>
      </div>
      <div>
        <dt class="text-[13px] text-muted-foreground">MTU / keepalive</dt>
        <dd class="mt-0.5 tabular-nums">{n.mtu} / {n.keepalive} s</dd>
      </div>
    </dl>
    {#if hub?.error}<div class="mt-4"><Alert kind="error">{hub.error}</Alert></div>{/if}
    {#each hub?.warnings ?? [] as w}<p class="mt-2 text-sm text-warning">{w}</p>{/each}
    {#if view.firewall?.length}
      <p class="mt-4 text-[13px] text-muted-foreground">
        The gateway's firewall must let {n.listen_port}/udp in: <code class="font-mono">{view.firewall[0]}</code>
      </p>
    {/if}
  </section>

  <section class="mt-8" aria-labelledby="members">
    <div class="flex items-baseline justify-between gap-4 mb-3">
      <h2 id="members" class="section-title">Members</h2>
      <span class="text-[13px] text-muted-foreground">{view.members.length} on the network</span>
    </div>
    <!-- Phones: a card each -->
    <ul class="md:hidden riveted px-4 py-1" data-testid="member-cards">
      {#each view.members as m (m.id)}
        <li class="border-b last:border-0 py-3.5" data-member={name(m)}>
          <div class="flex items-start justify-between gap-3">
            <span class="min-w-0">
              <span class="font-medium">{name(m)}</span>
              {#if m.kind !== "node"}<span class="text-[13px] text-muted-foreground"> · {m.kind === "gateway" ? "the hub" : "this Docktrine"}</span>{/if}
            </span>
            <span class="text-sm text-right shrink-0">{@render memberStatus(m)}</span>
          </div>
          <p class="mt-1 text-[13px] text-muted-foreground">
            <span class="font-mono">{m.address}</span>
            {#if m.kind !== "gateway"}
              · <span class="whitespace-nowrap">{m.last_handshake_at ? `handshake ${timeAgo(m.last_handshake_at)}` : "no handshake yet"}</span>
              · <span class="whitespace-nowrap">{bytes(m.rx_bytes)} / {bytes(m.tx_bytes)}</span>
            {/if}
            {#if m.endpoint}<span class="block font-mono">{m.endpoint}</span>{/if}
          </p>
          {#if manage}<div class="mt-2">{@render memberActions(m, "")}</div>{/if}
        </li>
      {/each}
    </ul>
    <div class="hidden md:block riveted relative overflow-x-auto">
      <table class="w-full text-sm" data-testid="members">
        <thead>
          <tr class="text-left text-[12px] uppercase tracking-[0.1em] text-muted-foreground">
            <th class="px-4 py-2.5 font-medium">Member</th>
            <th class="px-4 py-2.5 font-medium">Address</th>
            <th class="px-4 py-2.5 font-medium">Status</th>
            <th class="px-4 py-2.5 font-medium">Last handshake</th>
            <th class="px-4 py-2.5 font-medium">Endpoint</th>
            <th class="px-4 py-2.5 font-medium text-right">Received / sent</th>
            {#if manage}<th class="px-4 py-2.5 font-medium"><span class="sr-only">Actions</span></th>{/if}
          </tr>
        </thead>
        <tbody>
          {#each view.members as m (m.id)}
            <tr class="border-t align-top" data-member={name(m)}>
              <td class="px-4 py-3">
                <span class="font-medium">{name(m)}</span>
                {#if m.kind !== "node"}<span class="block text-[12px] text-muted-foreground">{m.kind === "gateway" ? "the hub" : "this Docktrine"}</span>{/if}
              </td>
              <td class="px-4 py-3 font-mono text-[13px]">{m.address}</td>
              <td class="px-4 py-3" data-testid="status">
                {@render memberStatus(m)}
              </td>
              <td class="px-4 py-3 whitespace-nowrap">
                {#if m.kind === "gateway"}<span class="text-muted-foreground">—</span>
                {:else if m.last_handshake_at}<span title={new Date(m.last_handshake_at).toLocaleString()}>{timeAgo(m.last_handshake_at)}</span>
                {:else}<span class="text-muted-foreground">never</span>{/if}
              </td>
              <td class="px-4 py-3 font-mono text-[13px]">{m.endpoint || "—"}</td>
              <td class="px-4 py-3 text-right tabular-nums whitespace-nowrap">
                {#if m.kind === "gateway"}—{:else}{bytes(m.rx_bytes)} / {bytes(m.tx_bytes)}{/if}
              </td>
              {#if manage}
                <td class="px-4 py-3">
                  {@render memberActions(m, "justify-end")}
                </td>
              {/if}
            </tr>
          {/each}
        </tbody>
      </table>
    </div>
    <p class="mt-3 text-[13px] text-muted-foreground">
      Up: a handshake in the last 3 minutes; stale after that, down (an alert) after 10. Intermittent nodes are asleep instead, with no alert.
      Move a node over from <a href="#/nodes" class="text-link hover:underline">Nodes</a>.
    </p>
  </section>
{/if}

{#if manage && view?.network}
  <section class="mt-8" aria-labelledby="devices">
    <div class="flex items-baseline justify-between gap-4 mb-3">
      <h2 id="devices" class="section-title">Devices</h2>
      <a href="#/devices" class="text-[13px] text-link hover:underline">Add your own</a>
    </div>
    <p class="text-sm text-muted-foreground mb-3 max-w-2xl">Everyone's laptops and phones. Each reaches the private services its owner may connect to.</p>
    <Devices everyone expiryDays={view.network.device_expiry_days} onExpiryChanged={() => load(true)} />
  </section>
{/if}

<NetworkLinks />
<Isolation />

{#snippet memberStatus(m: NetworkMember)}
  <span class="inline-flex items-center gap-2">
    <span class="light {light(m)}"></span>
    <span class={statusTone(m)}>{m.status}</span>
  </span>
  {#if m.intermittent}<span class="block text-[12px] text-muted-foreground">intermittent</span>{/if}
  {#if m.rotation}<span class="block text-[12px] text-warning" data-testid="rotation">key rotation {m.rotation}</span>{/if}
  {#if m.rotation_error}<span class="block text-[12px] text-destructive max-w-xs" data-testid="rotation-error">Last rotation failed: {m.rotation_error}</span>{/if}
{/snippet}

{#snippet memberActions(m: NetworkMember, align: string)}
  {#if m.kind === "node" && m.server}
    {@const b = busy[m.server]}
    <div class="flex flex-wrap {align} items-center gap-1.5">
      <label class="inline-flex items-center gap-1.5 text-[13px] mr-1" title="Asleep, not down, while it's away; no alerts">
        <input type="checkbox" checked={m.intermittent} disabled={!!b} onchange={(e) => setIntermittent(m, e.currentTarget.checked)} />
        Intermittent
      </label>
      <Button size="sm" variant="outline" disabled={!!b || m.rotation === "switching"} onclick={() => rotate(m)}>
        <KeyRound /> {b === "rotating" ? "Rotating…" : "Rotate key"}
      </Button>
      <Button size="sm" variant="ghost" disabled={!!b} onclick={() => leave(m)} title="Move back to its old address">
        <LogOut /> {b === "leaving" ? "Leaving…" : "Leave"}
      </Button>
    </div>
  {/if}
{/snippet}
