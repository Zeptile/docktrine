<script lang="ts">
  // The Network page: #/network (the gateway and every node; one opens in a
  // drawer at #/network/nodes/<node>), #/network/links[/<app>/<environment>] (which
  // apps may open which private services) and #/network/devices (everyone's, for
  // network.manage). Keys never reach the browser; rotating one is a button.
  import { onMount } from "svelte";
  import { api, ApiError, type LinksView, type NetworkDevice, type NetworkView, type Server } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import Alert from "./ui/Alert.svelte";
  import Loading from "./ui/Loading.svelte";
  import Readout from "./ui/Readout.svelte";
  import Devices from "./devices/Devices.svelte";
  import DeviceExpiry from "./devices/DeviceExpiry.svelte";
  import NetworkLinks from "./links/NetworkLinks.svelte";
  import { awaitsApproval } from "./links/util";
  import GatewayPanel from "./network/GatewayPanel.svelte";
  import NodeDrawer from "./network/NodeDrawer.svelte";
  import NodeTable from "./network/NodeTable.svelte";
  import { nodeRows, type Tab } from "./network/util";

  let { tab, item }: { tab?: string; item?: string } = $props();

  let view = $state<NetworkView | null>(null);
  let servers = $state<Server[] | null>(null);
  let links = $state<LinksView | null>(null);
  let devices = $state<NetworkDevice[] | null>(null);
  // What couldn't load, by part: the rest still shows
  let errors = $state<{ view?: string; servers?: string; links?: string }>({});

  let manage = $derived($canEverywhere("network.manage"));
  let on = $derived(!!view?.enabled && !!view.network);
  let active = $derived<Tab>(tab === "links" ? "links" : tab === "devices" && manage && on ? "devices" : "");
  let tabs = $derived<{ id: Tab; label: string }[]>([
    { id: "", label: "Nodes" },
    { id: "links", label: "Links" },
    ...(manage && on ? [{ id: "devices" as const, label: "Devices" }] : []),
  ]);

  let rows = $derived(nodeRows(on ? view!.members : [], servers ?? []));
  let open = $derived(tab === "nodes" && item ? rows.find((r) => r.name === item) : undefined);
  let members = $derived(rows.flatMap((r) => r.member ?? []));
  let up = $derived(members.filter((m) => m.status === "up").length);
  let isolated = $derived((servers ?? []).filter((s) => s.isolated).length);
  let toApprove = $derived((links?.links ?? []).filter(awaitsApproval).length);
  let online = $derived((devices ?? []).filter((d) => d.status === "up").length);

  async function part<T>(key: keyof typeof errors, what: string, get: () => Promise<T>, set: (v: T) => void) {
    try {
      set(await get());
      delete errors[key];
    } catch (e) {
      errors[key] = `Couldn't load ${what}${e instanceof ApiError ? `: ${e.message}` : ""}`;
    }
  }
  const loadNodes = async () => {
    await Promise.all([
      part("view", "the network", api.network.get, (v) => (view = v)),
      part("servers", "the nodes", api.servers.list, (v) => (servers = v)),
    ]);
  };
  const loadLinks = () => part("links", "the links", () => api.links.list(), (v) => (links = v));

  function load() {
    loadNodes();
    loadLinks();
    // On its own tab, the list loads itself and says so. Without it the
    // summary only lacks a number
    if (manage && active !== "devices") api.network.devices(true).then((d) => (devices = d)).catch(() => {});
  }

  onMount(() => {
    load();
    // Handshakes and traffic move; so does a rotation that's under way
    const t = setInterval(() => !document.hidden && load(), 15_000);
    return () => clearInterval(t);
  });

  function closeNode() {
    // Going elsewhere closes the drawer too: stay there
    if (tab === "nodes") location.hash = "#/network";
  }
</script>

<header class="mb-6">
  <h1 class="page-title">Network</h1>
  <p class="text-muted-foreground mt-1.5 max-w-3xl">
    A private WireGuard network for your nodes, the services apps share, and your own devices. Nodes dial out to the gateway, so they need no open port.
    <a href="#/docs/network" class="text-link hover:underline whitespace-nowrap">How it works</a>
  </p>
</header>

{#if errors.view}<Alert class="mb-6">{errors.view}</Alert>{/if}

{#if !view}
  {#if !errors.view}<Loading label="Loading the network" />{/if}
{:else}
  {#if on}
    <!-- Each one opens what it counts -->
    <div class="riveted px-3 sm:px-4 py-2 grid grid-cols-2 {manage ? 'sm:grid-cols-4' : 'sm:grid-cols-3'} sm:divide-x mb-6" data-testid="network-summary">
      <Readout id="up" label="Nodes up" value={up} of="of {members.length}" href="#/network" tone={members.some((m) => m.status === "down") ? "text-destructive" : members.some((m) => m.status === "stale") ? "text-warning" : ""} />
      <Readout id="isolated" label="Nodes isolated" value={servers ? isolated : "—"} of={servers ? `of ${servers.length}` : ""} href="#/network" />
      <Readout id="to-approve" label="Links to approve" value={links ? toApprove : "—"} href="#/network/links" tone={toApprove ? "text-warning" : ""} />
      {#if manage}<Readout id="online" label="Devices online" value={devices ? online : "—"} of={devices ? `of ${devices.length}` : ""} href="#/network/devices" />{/if}
    </div>
  {:else}
    <section class="riveted px-6 sm:px-8 py-6 mb-6" data-testid="network-off">
      <p class="font-medium">The network is off.</p>
      <p class="text-sm text-muted-foreground mt-1">
        Turn it on with <code class="font-mono text-[13px]">docktrine network enable --endpoint wg.example.com</code>, a public name for the gateway.
        Nothing changes for your nodes until they join it.
      </p>
    </section>
  {/if}

  <nav class="border-b flex gap-5 sm:gap-6 mb-6 overflow-x-auto [scrollbar-width:none]" aria-label="Network">
    {#each tabs as t (t.id)}
      {@const n = t.id === "links" ? links?.links.length : t.id === "devices" ? devices?.length : rows.length}
      <a
        href={t.id ? `#/network/${t.id}` : "#/network"}
        aria-current={active === t.id ? "page" : undefined}
        class="relative shrink-0 whitespace-nowrap py-2.5 text-sm font-medium {active === t.id ? 'text-foreground' : 'text-muted-foreground hover:text-foreground'}"
      >
        {t.label}
        {#if n}<span class="ml-1 text-[12px] tabular-nums text-muted-foreground">{n}</span>{/if}
        {#if active === t.id}<span class="absolute inset-x-0 bottom-0 h-[3px] bg-brass"></span>{/if}
      </a>
    {/each}
  </nav>

  {#if active === "links"}
    {#if errors.links}<Alert class="mb-4">{errors.links}</Alert>{/if}
    {#if links}<NetworkLinks view={links} app={item} onchange={loadLinks} />{:else if !errors.links}<Loading label="Loading the links" />{/if}
  {:else if active === "devices" && view.network}
    <p class="text-sm text-muted-foreground mb-4 max-w-3xl">
      Everyone's laptops and phones. Each reaches the private services its owner may connect to. Add your own under <a href="#/devices" class="text-link hover:underline">My devices</a>.
    </p>
    <Devices everyone onload={(d) => (devices = d)} />
    <div class="mt-6"><DeviceExpiry days={view.network.device_expiry_days} onchange={loadNodes} /></div>
  {:else}
    {#if on}<div class="mb-6"><GatewayPanel {view} /></div>{/if}
    {#if errors.servers}<Alert class="mb-4">{errors.servers}</Alert>{/if}
    {#if rows.length}
      <NodeTable {rows} {on} />
      <p class="mt-3 text-[13px] text-muted-foreground">Add a node, or move one onto the network, from <a href="#/nodes" class="text-link hover:underline">Nodes</a>.</p>
    {:else if servers}
      <p class="text-sm text-muted-foreground" data-testid="no-nodes">No nodes yet. <a href="#/nodes" class="text-link hover:underline">Add one</a></p>
    {:else if !errors.servers}
      <Loading label="Loading the nodes" />
    {/if}
  {/if}

  <NodeDrawer node={open} {on} onclose={closeNode} onchange={loadNodes} />
{/if}
