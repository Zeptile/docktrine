<script lang="ts">
  // How full something is, in words and as a bar: amber from three quarters,
  // red from nine tenths, where writes stop
  import { bytes } from "$lib/format";
  let { used, total }: { used: number; total?: number } = $props();
  let part = $derived(total ? Math.min(1, used / total) : 0);
</script>

<span class="block tabular-nums whitespace-nowrap">{bytes(used)}{#if total}<span class="text-muted-foreground">{" "}of {bytes(total)}</span>{/if}</span>
{#if total}
  <span class="block mt-1 h-1.5 w-full min-w-24 max-w-44 rounded-full bg-foreground/10 overflow-hidden" aria-hidden="true">
    <span class="block h-full rounded-full {part >= 0.9 ? 'bg-destructive' : part >= 0.75 ? 'bg-amber' : 'bg-success/70'}" style="width: max({used ? 3 : 0}px, {(part * 100).toFixed(1)}%)"></span>
  </span>
{/if}
