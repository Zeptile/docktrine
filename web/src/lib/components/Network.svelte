<script lang="ts">
  // The Network page: #/network (the gateway and every node; one opens in a
  // drawer at #/network/nodes/<node>), #/network/links[/<app>/<environment>] (which
  // apps may open which private services) and #/network/devices (everyone's, for
  // network.manage). Keys never reach the browser; rotating one is a button.
  import { onMount } from "svelte";
  import { api, ApiError, type LinksView, type NetworkDevice, type NetworkView, type Server as Node } from "$lib/api";
  import { canEverywhere } from "$lib/session";
  import Alert from "./ui/Alert.svelte";
  import Button from "./ui/Button.svelte";
  import Empty from "./ui/Empty.svelte";
  import Loading from "./ui/Loading.svelte";
  import PageHeader from "./ui/PageHeader.svelte";
  import Readout from "./ui/Readout.svelte";
  import Tabs from "./ui/Tabs.svelte";
  import { Server } from "lucide-svelte";
  import Devices from "./devices/Devices.svelte";
  import DeviceExpiry from "./devices/DeviceExpiry.svelte";
  import NetworkLinks from "./links/NetworkLinks.svelte";
  import { ties, waits } from "./links/orbit";
  import GatewayPanel from "./network/GatewayPanel.svelte";
  import NodeDrawer from "./network/NodeDrawer.svelte";
  import NodeTable from "./network/NodeTable.svelte";
  import { nodeRows, type Tab } from "./network/util";

  let { tab, item }: { tab?: string; item?: string } = $props();

  let view = $state<NetworkView | null>(null);
  let servers = $state<Node[] | null>(null);
  let links = $state<LinksView | null>(null);
  let devices = $state<NetworkDevice[] | null>(null);
  // What couldn't load, by part: the rest still shows
  let errors = $state<{ view?: string; servers?: string; links?: string }>({});

  let manage = $derived($canEverywhere("network.manage"));
  let on = $derived(!!view?.enabled && !!view.network);
  let active = $derived<Tab>(tab === "links" ? "links" : tab === "devices" && manage && on ? "devices" : "");

  let rows = $derived(nodeRows(on ? view!.members : [], servers ?? []));
  let open = $derived(tab === "nodes" && item ? rows.find((r) => r.name === item) : undefined);
  let members = $derived(rows.flatMap((r) => r.member ?? []));
  let up = $derived(members.filter((m) => m.status === "up").length);
  // Without the decisions no link uses yet
  let linked = $derived(links ? ties(links).filter((t) => !t.decision) : []);
  let tabs = $derived<{ id: Tab; label: string; href: string; count?: number }[]>([
    { id: "", label: "Nodes", href: "#/network", count: rows.length },
    { id: "links", label: "Links", href: "#/network/links", count: links ? linked.length : undefined },
    ...(manage && on ? [{ id: "devices" as const, label: "Devices", href: "#/network/devices", count: devices?.length }] : []),
  ]);
  let isolated = $derived((servers ?? []).filter((s) => s.isolated).length);
  let toApprove = $derived(linked.filter(waits).length);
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

<PageHeader title="Network">
  A private WireGuard network for your nodes, the services apps share, and your own devices. Nodes dial out to the gateway, so they need no open port.
  <a href="#/docs/network" class="text-link hover:underline whitespace-nowrap">How it works</a>
</PageHeader>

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
    <Empty title="The network is off" class="mb-6" data-testid="network-off">
      Turn it on with <code>docktrine network enable --endpoint wg.example.com</code>, a public name for the gateway.
      Nothing changes for your nodes until they join it.
    </Empty>
  {/if}

  <Tabs {tabs} {active} label="Network" />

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
      <Empty title="No nodes yet" icon={Server} data-testid="no-nodes">
        A node is a machine that runs your apps, reached over SSH.
        {#snippet action()}<Button href="#/nodes">Add a node</Button>{/snippet}
      </Empty>
    {:else if !errors.servers}
      <Loading label="Loading the nodes" />
    {/if}
  {/if}

  <NodeDrawer node={open} {on} onclose={closeNode} onchange={loadNodes} />
{/if}
