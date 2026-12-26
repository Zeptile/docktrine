<script lang="ts">
  // Lines for a file, such as docktrine.yaml, to copy
  import { copy } from "$lib/copy";
  import { Copy } from "lucide-svelte";
  let { text, label = "" }: { text: string; label?: string } = $props();
</script>

<div class="min-w-0">
  {#if label}<p class="text-[13px] text-muted-foreground mb-1">{label}</p>{/if}
  <div class="relative">
    <pre class="font-mono text-[12px] bg-card border rounded-md pl-3 pr-10 py-2 overflow-x-auto">{text}</pre>
    <button type="button" class="absolute right-1 top-1 p-1.5 rounded-md bg-card text-muted-foreground hover:text-foreground" aria-label="Copy the lines" onclick={() => copy(text, "the lines")}><Copy class="size-3.5" /></button>
  </div>
</div>
