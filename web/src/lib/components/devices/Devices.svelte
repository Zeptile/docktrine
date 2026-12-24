<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type NetworkDevice } from "$lib/api";
  import { bytes, timeAgo, timeUntil } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import Loading from "../ui/Loading.svelte";
  import NewDevice from "./NewDevice.svelte";
  import { Laptop, Plus, RefreshCw, Trash2 } from "lucide-svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Table from "../ui/Table.svelte";
  import type { Column } from "../ui/table";

  // Devices on the WireGuard network: your own (My devices), or everyone's
  // for network.manage on the Network page.
  interface Props {
    everyone?: boolean;
    // Told of every list it loads
    onload?: (devices: NetworkDevice[]) => void;
  }
  let { everyone = false, onload }: Props = $props();

  let devices = $state<NetworkDevice[] | null>(null);
  let error = $state<string | null>(null);
  let busy = $state<Record<number, string>>({});
  let adding = $state(false);

  onMount(() => {
    load();
    // Last seen moves
    const t = setInterval(load, 15000);
    return () => clearInterval(t);
  });

  async function load() {
    try {
      devices = await api.network.devices(everyone);
      onload?.(devices);
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't load the devices";
    }
  }

  function light(d: NetworkDevice) {
    switch (d.status) {
      case "up":
        return "light-live";
      case "expired":
        return "light-failed";
      case "stale":
      case "joining":
        return "light-deploying";
      default:
        return "light-off";
    }
  }

  function statusText(d: NetworkDevice) {
    // Devices sleep, they're never down
    if (d.status === "asleep") return "away";
    if (d.status === "joining") return "not connected yet";
    return d.status;
  }

  function expiry(d: NetworkDevice) {
    if (!d.expires_at) return "never";
    if (d.status === "expired" || new Date(d.expires_at) <= new Date()) return "expired";
    return `in ${timeUntil(d.expires_at)}`;
  }

  async function renew(d: NetworkDevice) {
    busy[d.id] = "renewing";
    try {
      const r = await api.network.renewDevice(d.id);
      toast(r.expires_at ? `${d.name} renewed: it lasts until ${new Date(r.expires_at).toLocaleDateString()}` : `${d.name} renewed`);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't renew it", "error");
    } finally {
      delete busy[d.id];
      load();
    }
  }

  async function remove(d: NetworkDevice) {
    const whose = everyone ? `${d.owner}'s ` : "";
    const ok = await confirmAction({
      title: `Remove ${whose}${d.name}?`,
      message: `The gateway drops it within seconds and its config stops working for good. To bring it back, add it again and set it up with the new config.`,
      confirmLabel: "Remove device",
      danger: true,
    });
    if (!ok) return;
    busy[d.id] = "removing";
    try {
      await api.network.removeDevice(d.id);
      toast(`${d.name} removed`);
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't remove it", "error");
    } finally {
      delete busy[d.id];
      load();
    }
  }

  const columns: Column[] = [
    { id: "device", label: "Device" },
    { id: "address", label: "Address" },
    { id: "seen", label: "Last seen", card: "corner" },
    { id: "from", label: "Connects from", wide: true },
    { id: "expires", label: "Key expires" },
    { id: "traffic", label: "Received / sent", align: "right", wide: true },
    { id: "actions", label: "Actions", quiet: true },
  ];
</script>

{#if !everyone}
  <div class="flex flex-wrap items-center gap-2 mb-4">
    <Button onclick={() => (adding = true)} data-testid="add-device"><Plus /> Add a device</Button>
    <Button variant="outline" size="sm" onclick={load} aria-label="Refresh"><RefreshCw /> Refresh</Button>
  </div>
{/if}

{#if error}<div class="mb-4"><Alert kind="error">{error}</Alert></div>{/if}

{#if devices === null && !error}
  <Loading label="Loading devices" />
{:else if devices && devices.length === 0}
  <Empty title="No devices yet" icon={Laptop} data-testid="no-devices">
    {everyone ? "Nobody has added a laptop or phone." : "Add your laptop or phone to reach your private services from it."}
  </Empty>
{:else if devices}
  <Table {columns} data-testid="devices">
    {#each devices as d (d.id)}
      {@const b = busy[d.id]}
      <tr data-device={d.name} data-owner={d.owner}>
        <Cell col="device">
          <span class="font-medium">{d.name}</span>
          {#if everyone}<span class="block text-[12px] text-muted-foreground">{d.owner}</span>{/if}
          {#if d.temporary}<span class="block text-[12px] text-muted-foreground">docktrine connect</span>{/if}
        </Cell>
        <Cell col="address" class="font-mono">{d.address}</Cell>
        <Cell col="seen" class="whitespace-nowrap" data-testid="last-seen">
          <span class="inline-flex items-center gap-2">
            <span class="light {light(d)}"></span>
            {#if d.last_handshake_at}<span title={new Date(d.last_handshake_at).toLocaleString()}>{timeAgo(d.last_handshake_at)}</span>
            {:else}<span class="text-muted-foreground">never</span>{/if}
          </span>
          <span class="block text-[12px] text-muted-foreground">{statusText(d)}</span>
        </Cell>
        <Cell col="from" class="font-mono text-muted-foreground">{d.endpoint}</Cell>
        <Cell col="expires" data-testid="expiry">
          <span class={d.status === "expired" ? "text-destructive" : d.expires_soon ? "text-warning" : ""} title={d.expires_at ? new Date(d.expires_at).toLocaleString() : undefined}>{expiry(d)}</span>
          {#if d.expires_soon && d.status !== "expired"}<span class="block text-[12px] text-warning">renew it soon</span>{/if}
          {#if d.status === "expired"}<span class="block text-[12px] text-muted-foreground">renew to use the same config again</span>{/if}
        </Cell>
        <Cell col="traffic" class="whitespace-nowrap">{bytes(d.rx_bytes)} / {bytes(d.tx_bytes)}</Cell>
        <Cell col="actions">
          <div class="row-actions">
            {#if d.expires_at}
              <Button size="sm" variant={d.expires_soon ? "outline" : "ghost"} disabled={!!b} onclick={() => renew(d)} title="It lasts its full time again from now">
                <RefreshCw /> {b === "renewing" ? "Renewing…" : "Renew"}
              </Button>
            {/if}
            <Button size="sm" variant="ghost" disabled={!!b} onclick={() => remove(d)} aria-label="Remove {d.name}">
              <Trash2 /> {b === "removing" ? "Removing…" : "Remove"}
            </Button>
          </div>
        </Cell>
      </tr>
    {/each}
  </Table>
{/if}

<NewDevice open={adding} onclose={() => (adding = false)} onadded={load} />
