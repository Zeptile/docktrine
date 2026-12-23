<script lang="ts">
  // How long devices' keys last, for network.manage: a line, and its form
  // once Change is pressed. 0 days: they don't expire.
  import { api, ApiError } from "$lib/api";
  import { toast } from "$lib/toast";
  import Button from "../ui/Button.svelte";
  import { Pencil } from "lucide-svelte";

  let { days: current, onchange }: { days: number; onchange: () => void } = $props();

  let editing = $state(false);
  let days = $state("");
  let never = $state(false);
  let saving = $state(false);

  function edit() {
    never = current === 0;
    days = String(current || 90);
    editing = true;
  }

  async function save(e: SubmitEvent) {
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
      editing = false;
      onchange();
    } catch (err) {
      toast(err instanceof ApiError ? err.message : "Couldn't save", "error");
    } finally {
      saving = false;
    }
  }
</script>

<div class="riveted px-5 sm:px-6 py-4" data-testid="device-expiry">
  {#if editing}
    <form class="flex flex-wrap items-center gap-x-4 gap-y-3" onsubmit={save}>
      <div class="flex items-center gap-2">
        <label for="expiry-days" class="text-sm font-semibold">Keys last</label>
        <input id="expiry-days" type="number" min="1" step="1" class="input w-24" bind:value={days} disabled={never} />
        <span class="text-sm text-muted-foreground">days</span>
      </div>
      <label class="inline-flex items-center gap-2 text-sm"><input type="checkbox" bind:checked={never} /> Never expire</label>
      <div class="flex gap-2 sm:ml-auto">
        <Button type="submit" size="sm" disabled={saving}>{saving ? "Saving…" : "Save"}</Button>
        <Button size="sm" variant="ghost" type="button" disabled={saving} onclick={() => (editing = false)}>Cancel</Button>
      </div>
      <p class="basis-full text-[13px] text-muted-foreground">
        A new length counts from when a device is next added or renewed. Turning expiry off also covers the devices that haven't expired yet.
      </p>
    </form>
  {:else}
    <div class="flex flex-wrap items-center gap-x-5 gap-y-3">
      <div class="min-w-0 grow basis-64">
        <p class="text-sm font-semibold">{current ? `Keys last ${current} days` : "Keys never expire"}</p>
        <p class="text-[13px] text-muted-foreground mt-1">
          {current ? "From when a device is added or renewed. Owners are warned 7 days before." : "A device stays until someone removes it."}
        </p>
      </div>
      <Button size="sm" variant="outline" onclick={edit}><Pencil /> Change</Button>
    </div>
  {/if}
</div>
