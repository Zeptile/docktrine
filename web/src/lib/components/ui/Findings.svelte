<script lang="ts">
  // What a look at a machine found, worst first; what's fine is folded away.
  // Checks is for before a change: it has no "unknown", nor what to do
  import type { MachineCheck } from "$lib/api";
  import { LEVEL, count, worstFirst } from "$lib/security";
  import { ChevronRight } from "lucide-svelte";
  import Button from "./Button.svelte";
  import { lamp, tone } from "./state";

  // action: a button that solves it, in place of what to do
  let { checks, action }: { checks: MachineCheck[]; action?: (c: MachineCheck) => { label: string; href: string } | undefined } = $props();
  let sorted = $derived(worstFirst(checks));
  let open = $derived(sorted.filter((c) => c.status !== "ok"));
  let fine = $derived(sorted.filter((c) => c.status === "ok"));
</script>

{#snippet line(c: MachineCheck)}
  {@const act = action?.(c)}
  <li class="border-b last:border-0 grid grid-cols-[auto_minmax(0,1fr)] sm:grid-cols-[auto_minmax(0,1fr)_auto] items-start gap-x-3.5 gap-y-2 py-3" data-check={c.id}>
    <span class="flex h-5 items-center"><span class="light {lamp[LEVEL[c.status]]}"></span></span>
    <div class="min-w-0 [overflow-wrap:anywhere]">
      <p class="{c.status === 'ok' ? '' : 'font-medium'} {tone[LEVEL[c.status]]}">{c.title}</p>
      {#if c.detail}<p class="text-[13px] text-muted-foreground mt-0.5">{c.detail}</p>{/if}
      {#if c.fix && !act}<p class="text-[13px] mt-1.5"><span class="font-medium">What to do:</span> {c.fix}</p>{/if}
    </div>
    {#if act}<Button size="sm" variant="outline" class="col-start-2 sm:col-start-auto justify-self-start" href={act.href}>{act.label}</Button>{/if}
  </li>
{/snippet}

<div class="riveted px-4 sm:px-6 py-1.5 text-sm">
  {#if open.length}<ul>{#each open as c (c.id)}{@render line(c)}{/each}</ul>{/if}
  {#if fine.length}
    <details class="group {open.length ? 'border-t' : ''}" open={!open.length}>
      <summary class="flex items-center gap-3.5 py-3 cursor-pointer list-none [&::-webkit-details-marker]:hidden">
        <span class="light light-live"></span><span class="grow">{count(fine.length, "check")} {fine.length === 1 ? "is" : "are"} fine</span>
        <ChevronRight class="size-4 text-muted-foreground transition-transform group-open:rotate-90" aria-hidden="true" />
      </summary>
      <ul class="border-t">{#each fine as c (c.id)}{@render line(c)}{/each}</ul>
    </details>
  {/if}
</div>
