<script lang="ts">
  // Which part of a long list is on screen, and the way to the rest
  import { ChevronLeft, ChevronRight } from "lucide-svelte";
  let { page = $bindable(1), size, total, label }: { page?: number; size: number; total: number; label: string } = $props();
  let pages = $derived(Math.max(1, Math.ceil(total / size)));
  let current = $derived(Math.min(page, pages));
  const button = "h-8 px-2 inline-flex items-center rounded-md hover:bg-muted hover:text-foreground disabled:opacity-30 disabled:pointer-events-none";
</script>

{#if total > size}
  <nav class="mt-3 flex items-center justify-between gap-3 text-sm text-muted-foreground" aria-label={label}>
    <span class="tabular-nums">{(current - 1) * size + 1}–{Math.min(current * size, total)} of {total}</span>
    <span class="flex items-center gap-1">
      <button class={button} disabled={current === 1} onclick={() => (page = current - 1)} aria-label="Previous page"><ChevronLeft class="size-4" /></button>
      <span class="tabular-nums">Page {current} of {pages}</span>
      <button class={button} disabled={current === pages} onclick={() => (page = current + 1)} aria-label="Next page"><ChevronRight class="size-4" /></button>
    </span>
  </nav>
{/if}
