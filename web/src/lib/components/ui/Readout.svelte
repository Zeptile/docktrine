<script lang="ts">
  // One number of a summary plate, a link to what it counts when it has one.
  // Several sit side by side in a riveted, divided grid.
  import { ChevronRight } from "lucide-svelte";

  let { label, value, of = "", href = "", tone = "", id }: { label: string; value: string | number; of?: string; href?: string; tone?: string; id: string } = $props();
</script>

<svelte:element this={href ? "a" : "div"} href={href || undefined} class="group relative min-w-0 px-3 sm:px-5 pt-2.5 pb-3 {href ? 'hover:bg-muted/40' : ''} rounded-md" data-testid="readout-{id}">
  <span class="flex items-center gap-1 text-[11px] uppercase tracking-[0.12em] font-medium text-muted-foreground group-hover:text-foreground whitespace-nowrap">
    <span class="truncate">{label}</span>{#if href}<ChevronRight class="size-3 opacity-0 group-hover:opacity-100 transition-opacity" />{/if}
  </span>
  <span class="block font-slab font-bold text-[1.6rem] leading-tight tabular-nums {tone}">{value}{#if of}<span class="text-sm font-sans font-normal text-muted-foreground ml-1.5">{of}</span>{/if}</span>
</svelte:element>
