<script lang="ts">
  // The environment's LogsPanel, with a node to choose when there are more
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import { Pause } from "lucide-svelte";
  import { LOGS, primary, type Db } from "../data";
  import Terminal from "../parts/Terminal.svelte";
  let { db }: { db: Db } = $props();
  let from = $state(0);
  $effect(() => { from = primary(db)!.number; });
  let one = $derived(db.instances.find((i) => i.number === from));
  const select = "select-on-iron h-8 rounded-md bg-white/10 border border-white/15 pl-2 pr-7 text-[13px] [&>option]:bg-[rgb(var(--terminal))]";
</script>

{#if one?.level === "bad" && one.role === "primary"}
  <Alert class="mb-4">Couldn't reach {one.node}: no answer.</Alert>
{/if}
<Terminal>
  {#snippet bar()}
    <span class="flex flex-wrap items-center gap-x-5 gap-y-2">
      {#if db.instances.length > 1}<label class="flex items-center gap-2">From <select class={select} bind:value={from}>{#each db.instances as i (i.number)}<option value={i.number}>{i.node}, {i.role}</option>{/each}</select></label>{/if}
      <label class="flex items-center gap-2">Last <select class={select}><option>200</option><option>1,000</option></select> lines</label>
      <label class="flex items-center gap-2"><input type="checkbox" checked class="w-4 h-4 accent-[rgb(var(--brass))]" /> Follow new output</label>
    </span>
    <Button size="sm" variant="secondary"><Pause /> Pause</Button>
  {/snippet}
  {one?.level === "bad" ? "No output." : LOGS}
</Terminal>
