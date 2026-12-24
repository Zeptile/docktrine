<script lang="ts">
  // More or less memory and CPUs. It restarts for it
  import { api, type Check, type DatabaseChange, type DatabaseDetails } from "$lib/api";
  import { primary } from "$lib/databases";
  import Preflight from "../launch/Preflight.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Size from "./Size.svelte";

  interface Props {
    db: DatabaseDetails;
    open: boolean;
    busy: boolean;
    onclose: () => void;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, open, busy, onclose, change }: Props = $props();

  let memory = $state("");
  let cpus = $state("");
  let sizes = $state<number[] | null>(null);
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  let sending = $state(false);
  let refused = $state("");

  let was = $derived({ memory: String(db.memory_mb), cpus: String(db.cpus) });
  $effect(() => {
    if (!open) return;
    sizes = null;
    refused = "";
    sending = false;
    api.databases.options().then((o) => o.memory_mb, () => []).then((list) => {
      ({ memory, cpus } = was);
      sizes = list;
    });
  });

  let request = $derived(open && sizes && (memory !== was.memory || cpus !== was.cpus) ? { node: primary(db)?.server ?? "", memory_mb: Number(memory), cpus: Number(cpus) } : null);
  let ready = $derived(!!request && !checking && !busy && !sending && checks.length > 0 && !checks.some((c) => c.status === "failed"));

  async function apply() {
    if (!request || !ready) return;
    sending = true;
    refused = "";
    const { memory_mb, cpus } = request;
    if (await change(() => api.databases.setSettings(db.name, { memory_mb, cpus }), (why) => (refused = why))) onclose();
    sending = false;
  }
</script>

<Drawer {open} title="Memory and CPUs" subtitle={db.name} {onclose}>
  <form id="size-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); apply(); }}>
    {#if sizes}<Size {sizes} bind:memory bind:cpus />{/if}
    <div data-testid="size-checks">
      {#if request}
        <Preflight {request} check={({ memory_mb, cpus }, signal) => api.databases.preflightSettings(db.name, { memory_mb, cpus }, signal)} bind:checks bind:checking />
      {:else}
        <div class="mt-5 pt-5 border-t"><Checks checks={[{ status: "info", title: "Nothing changed yet" }]} /></div>
      {/if}
    </div>
    {#if refused}<Alert>{refused}</Alert>{/if}
  </form>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="size-form" disabled={!ready}>{sending ? "Changing" : "Change and restart"}</Button>
    </div>
  {/snippet}
</Drawer>
