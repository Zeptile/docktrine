<script lang="ts">
  // A change that's running, over every tab of what it changes: its steps,
  // where it is, and the way to its log. On a phone only the step it's at.
  import { Check } from "lucide-svelte";
  import { duration } from "$lib/format";
  import Button from "$lib/components/ui/Button.svelte";
  import type { Running } from "../data";
  let { running, log }: { running: Running; log: string } = $props();
</script>

<section class="riveted px-4 sm:px-6 py-4" aria-label={running.title} data-testid="progress">
  <div class="flex flex-wrap items-center justify-between gap-x-4 gap-y-2">
    <h2 class="text-sm font-semibold inline-flex items-center gap-2.5"><span class="light light-deploying"></span>{running.title}</h2>
    <span class="flex items-center gap-3 text-[13px] text-muted-foreground tabular-nums">{duration(running.since)}<Button size="sm" variant="outline" href={log}>Log</Button></span>
  </div>
  <p class="sm:hidden text-[13px] mt-1">Step {running.at + 1} of {running.phases.length}: {running.phases[running.at]}</p>
  <ol class="hidden sm:grid gap-3 mt-3" style="grid-template-columns: repeat({running.phases.length}, minmax(0, 1fr))">
    {#each running.phases as p, i (p)}
      <li class="border-t-[3px] pt-1.5 text-[13px] {i < running.at ? 'border-success text-muted-foreground' : i === running.at ? 'border-amber font-medium' : 'border-border text-muted-foreground'}" aria-current={i === running.at ? "step" : undefined}>
        {#if i < running.at}<Check class="inline size-3.5 -mt-0.5 mr-1 text-success" aria-label="Done" />{/if}{p}
      </li>
    {/each}
  </ol>
  {#if running.note}<p class="text-[13px] text-muted-foreground mt-2">{running.note}</p>{/if}
</section>
