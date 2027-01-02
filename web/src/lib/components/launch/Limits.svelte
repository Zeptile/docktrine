<script lang="ts">
  // The most memory and CPU it may use: two fields for one container, a line
  // for each limited service of a stack.
  import { Gauge, X } from "lucide-svelte";
  import type { StackService } from "$lib/api";
  import { cpuCount, memorySize, tidyMemory, type LimitRow } from "$lib/resources";
  import Button from "../ui/Button.svelte";

  // services: a stack's; undefined for an app of one container
  let { rows = $bindable(), services }: { rows: LimitRow[]; services?: StackService[] } = $props();

  // What the compose file itself says applies to a field left empty
  const inFile = (name: string) => services?.find((s) => s.name === name);
  const memoryHint = (name: string) => { const n = inFile(name)?.memory_bytes; return n ? `${memorySize(n)}, from the file` : "No limit"; };
  const cpuHint = (name: string) => { const n = inFile(name)?.cpus; return n ? `${cpuCount(n)}, from the file` : "No limit"; };
  // One it has limits for may have left the file
  const choices = (row: LimitRow) => [...new Set([...(services ?? []).map((s) => s.name), row.service])].filter((n) => n && (n === row.service || !rows.some((r) => r.service === n)));
  let free = $derived((services ?? []).filter((s) => !rows.some((r) => r.service === s.name)));
  const tidy = (row: LimitRow) => (row.memory = tidyMemory(row.memory) ?? row.memory);
</script>

{#if !services}
  {#if rows[0]}
    <div class="grid sm:grid-cols-2 gap-4">
      <div>
        <label for="limit-memory" class="label">Memory <span class="text-muted-foreground font-normal">(optional)</span></label>
        <input id="limit-memory" bind:value={rows[0].memory} onblur={() => tidy(rows[0])} class="input font-mono" placeholder="No limit" autocomplete="off" spellcheck="false" />
        <p class="hint">Like 512MB or 2GB. Past it, the app is killed and starts again.</p>
      </div>
      <div>
        <label for="limit-cpus" class="label">CPUs <span class="text-muted-foreground font-normal">(optional)</span></label>
        <input id="limit-cpus" bind:value={rows[0].cpus} class="input font-mono" inputmode="decimal" placeholder="No limit" autocomplete="off" spellcheck="false" />
        <p class="hint">Like 0.5 or 2. At it, the app slows down.</p>
      </div>
    </div>
  {/if}
{:else}
  {#if rows.length}
    <ul class="space-y-4 sm:space-y-2 mb-3">
      {#each rows as row, i (row)}
        <li class="grid grid-cols-[minmax(0,1fr)_minmax(0,1fr)_auto] sm:grid-cols-[minmax(0,1.2fr)_minmax(0,1fr)_minmax(0,1fr)_auto] gap-2 items-center">
          <select bind:value={row.service} class="input font-mono h-9 col-span-3 sm:col-span-1" aria-label="Service">
            {#each choices(row) as name (name)}<option value={name}>{name}</option>{/each}
          </select>
          <input bind:value={row.memory} onblur={() => tidy(row)} class="input font-mono h-9" placeholder={memoryHint(row.service)} aria-label="Memory limit of {row.service}" title="Memory, like 512MB or 2GB" autocomplete="off" spellcheck="false" />
          <input bind:value={row.cpus} class="input font-mono h-9" inputmode="decimal" placeholder={cpuHint(row.service)} aria-label="CPU limit of {row.service}" title="CPUs, like 0.5 or 2" autocomplete="off" spellcheck="false" />
          <button type="button" class="h-9 w-9 grid place-items-center rounded-md text-muted-foreground hover:text-foreground hover:bg-muted" aria-label="Remove the limits of {row.service}" onclick={() => rows.splice(i, 1)}>
            <X class="w-4 h-4" />
          </button>
        </li>
      {/each}
    </ul>
  {/if}
  <Button size="sm" type="button" variant="outline" disabled={!free.length} onclick={() => rows.push({ service: free[0].name, memory: "", cpus: "" })}><Gauge /> Limit a service</Button>
  <p class="hint">
    Memory like 512MB or 2GB, then CPUs like 0.5 or 2. Past its memory a service is killed and starts again; at its CPUs it slows down.
    The others keep what the compose file says.
  </p>
{/if}
