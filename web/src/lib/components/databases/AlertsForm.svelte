<script lang="ts">
  // When its measurements become alerts
  import { api, ApiError, type DatabaseDetails } from "$lib/api";
  import { toast } from "$lib/toast";
  import { untrack } from "svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";

  let { db, open, here, changed }: { db: DatabaseDetails; open: boolean; here: string; changed: () => void } = $props();

  let disk = $state(0);
  let late = $state(0);
  let taken = $state(0);
  let sending = $state(false);
  let refused = $state("");
  const close = () => (location.hash = here);

  $effect(() => {
    if (!open) return;
    // The page asks again meanwhile, which mustn't undo what is typed
    const now = untrack(() => db.monitoring.alerts);
    [disk, late, taken, refused] = [now.disk_days, now.lag_minutes, now.connections_percent, ""];
  });

  async function save() {
    if (sending) return;
    sending = true;
    refused = "";
    try {
      await api.databases.setAlerts(db.name, { disk_days: disk, lag_minutes: late, connections_percent: taken });
      toast("Saved. It alerts by these within a minute");
      changed();
      close();
    } catch (e) {
      refused = e instanceof ApiError ? e.message : "Couldn't save: the server didn't answer";
    }
    sending = false;
  }
</script>

<Drawer {open} title="Alerts" subtitle={db.name} onclose={close}>
  <form id="alerts-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); save(); }}>
    <div><label class="label" for="alert-disk">Disk full within, in days</label><input id="alert-disk" class="input" type="number" required min="1" max="90" bind:value={disk} /></div>
    <div><label class="label" for="alert-lag">A replica is behind for, in minutes</label><input id="alert-lag" class="input" type="number" required min="1" max="1440" bind:value={late} /></div>
    <div><label class="label" for="alert-connections">Connections taken, in percent</label><input id="alert-connections" class="input" type="number" required min="10" max="100" bind:value={taken} /></div>
    {#if refused}<Alert>{refused}</Alert>{/if}
    <p class="text-[13px] text-muted-foreground border-t pt-4">A database that doesn't answer, a failed or late snapshot and a replica that stopped always alert.</p>
  </form>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" href={here}>Cancel</Button>
      <Button type="submit" form="alerts-form" disabled={sending}>{sending ? "Saving" : "Save"}</Button>
    </div>
  {/snippet}
</Drawer>
