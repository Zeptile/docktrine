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
  import { Plus, RefreshCw, Trash2 } from "lucide-svelte";

  // Devices on the WireGuard network: your own (My devices), or everyone's
  // for network.manage on the Network page, with the expiry setting.
  interface Props {
    everyone?: boolean;
    // The network's setting, on the Network page; 0: keys don't expire
    expiryDays?: number;
    onExpiryChanged?: () => void;
  }
  let { everyone = false, expiryDays, onExpiryChanged }: Props = $props();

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

  // The expiry setting
  let days = $state("");
  let never = $state(false);
  let saving = $state(false);
  $effect(() => {
    if (expiryDays === undefined) return;
    never = expiryDays === 0;
    days = String(expiryDays || 90);
  });

  async function saveExpiry(e: SubmitEvent) {
    e.preventDefault();
    const n = never ? 0 : Number(days);
    if (!never && (!Number.isInteger(n) || n < 1)) {
      toast("Days: a whole number, 1 or more", "error");
      return;
    }
    saving = true;
    try {
      await api.network.setDeviceExpiry(n);
      toast(n ? `New and renewed keys last ${n} days` : "Device keys don't expire any more");
      onExpiryChanged?.();
      load();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Couldn't save", "error");
    } finally {
      saving = false;
    }
  }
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
  <p class="text-sm text-muted-foreground" data-testid="no-devices">
    {everyone ? "Nobody has added a device yet." : "No devices yet. Add your laptop or phone to reach your private services from it."}
  </p>
{:else if devices}
  <!-- Phones: a card each -->
  <ul class="md:hidden riveted px-4 py-1" data-testid="device-cards">
    {#each devices as d (d.id)}
      {@const b = busy[d.id]}
      <li class="border-b last:border-0 py-3.5" data-device={d.name} data-owner={d.owner}>
        <div class="flex items-center justify-between gap-3">
          <span class="font-medium truncate">{d.name}{#if everyone}<span class="font-normal text-muted-foreground"> · {d.owner}</span>{/if}</span>
          <span class="inline-flex items-center gap-2 text-sm shrink-0" data-testid="last-seen">
            <span class="light {light(d)}"></span>
            {d.last_handshake_at ? timeAgo(d.last_handshake_at) : "never seen"}<span class="sr-only">, {statusText(d)}</span>
          </span>
        </div>
        <p class="mt-1 text-[13px] text-muted-foreground">
          <span class="font-mono">{d.address}</span> · key expires
          <span class={d.status === "expired" ? "text-destructive" : d.expires_soon ? "text-warning" : ""} data-testid="expiry">{expiry(d)}</span>
        </p>
        <div class="mt-2 flex gap-1.5">
          {#if d.expires_at}
            <Button size="sm" variant="outline" disabled={!!b} onclick={() => renew(d)}><RefreshCw /> {b === "renewing" ? "Renewing…" : "Renew"}</Button>
          {/if}
          <Button size="sm" variant="ghost" disabled={!!b} onclick={() => remove(d)} aria-label="Remove {d.name}"><Trash2 /> {b === "removing" ? "Removing…" : "Remove"}</Button>
        </div>
      </li>
    {/each}
  </ul>
  <div class="hidden md:block riveted overflow-x-auto">
    <table class="w-full text-sm" data-testid="devices">
      <thead>
        <tr class="text-left text-[12px] uppercase tracking-[0.1em] text-muted-foreground">
          <th class="px-4 py-2.5 font-medium">Device</th>
          <th class="px-4 py-2.5 font-medium">Address</th>
          <th class="px-4 py-2.5 font-medium">Last seen</th>
          <th class="px-4 py-2.5 font-medium">Key expires</th>
          <th class="px-4 py-2.5 font-medium text-right">Received / sent</th>
          <th class="px-4 py-2.5 font-medium"><span class="sr-only">Actions</span></th>
        </tr>
      </thead>
      <tbody>
        {#each devices as d (d.id)}
          {@const b = busy[d.id]}
          <tr class="border-t align-top" data-device={d.name} data-owner={d.owner}>
            <td class="px-4 py-3">
              <span class="font-medium">{d.name}</span>
              {#if everyone}<span class="block text-[12px] text-muted-foreground">{d.owner}</span>{/if}
              {#if d.temporary}<span class="block text-[12px] text-muted-foreground">docktrine connect</span>{/if}
            </td>
            <td class="px-4 py-3 font-mono text-[13px]">{d.address}</td>
            <td class="px-4 py-3 whitespace-nowrap" data-testid="last-seen">
              <span class="inline-flex items-center gap-2">
                <span class="light {light(d)}"></span>
                {#if d.last_handshake_at}<span title={new Date(d.last_handshake_at).toLocaleString()}>{timeAgo(d.last_handshake_at)}</span>
                {:else}<span class="text-muted-foreground">never</span>{/if}
              </span>
              <span class="block text-[12px] text-muted-foreground">{statusText(d)}{#if d.endpoint}, from <span class="font-mono">{d.endpoint}</span>{/if}</span>
            </td>
            <td class="px-4 py-3 whitespace-nowrap" data-testid="expiry">
              <span class={d.status === "expired" ? "text-destructive" : d.expires_soon ? "text-warning" : ""} title={d.expires_at ? new Date(d.expires_at).toLocaleString() : undefined}>{expiry(d)}</span>
              {#if d.expires_soon && d.status !== "expired"}<span class="block text-[12px] text-warning">renew it soon</span>{/if}
              {#if d.status === "expired"}<span class="block text-[12px] text-muted-foreground">renew to use the same config again</span>{/if}
            </td>
            <td class="px-4 py-3 text-right tabular-nums whitespace-nowrap">{bytes(d.rx_bytes)} / {bytes(d.tx_bytes)}</td>
            <td class="px-4 py-3">
              <div class="flex justify-end gap-1.5">
                {#if d.expires_at}
                  <Button size="sm" variant="outline" disabled={!!b} onclick={() => renew(d)} title="It lasts its full time again from now">
                    <RefreshCw /> {b === "renewing" ? "Renewing…" : "Renew"}
                  </Button>
                {/if}
                <Button size="sm" variant="ghost" disabled={!!b} onclick={() => remove(d)} aria-label="Remove {d.name}">
                  <Trash2 /> {b === "removing" ? "Removing…" : "Remove"}
                </Button>
              </div>
            </td>
          </tr>
        {/each}
      </tbody>
    </table>
  </div>
{/if}

{#if everyone && expiryDays !== undefined}
  <form class="mt-5 flex flex-wrap items-end gap-x-4 gap-y-3" onsubmit={saveExpiry} data-testid="device-expiry">
    <div>
      <label for="expiry-days" class="label">Device keys last</label>
      <div class="flex items-center gap-2">
        <input id="expiry-days" type="number" min="1" step="1" class="input w-24" bind:value={days} disabled={never} />
        <span class="text-sm text-muted-foreground">days</span>
      </div>
    </div>
    <label class="inline-flex items-center gap-2 text-sm h-10">
      <input type="checkbox" bind:checked={never} /> Never expire
    </label>
    <Button type="submit" variant="outline" disabled={saving}>{saving ? "Saving…" : "Save"}</Button>
    <p class="basis-full text-[13px] text-muted-foreground">
      From when a device is added or renewed; owners are warned 7 days before. Turning expiry off applies to the devices that haven't expired yet too.
    </p>
  </form>
{/if}

<NewDevice open={adding} onclose={() => (adding = false)} onadded={load} />
