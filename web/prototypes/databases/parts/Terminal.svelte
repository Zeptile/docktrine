<script lang="ts">
  // Only the look of LogsPanel and Console, which need a server
  import type { Snippet } from "svelte";
  let { bar, children }: { bar: Snippet; children: Snippet } = $props();
</script>

<div class="rounded-lg overflow-hidden flex flex-col terminal">
  <div class="font-sans px-4 py-2.5 border-b border-white/10 flex flex-wrap items-center justify-between gap-3 text-sm">{@render bar()}</div>
  <pre class="p-5 overflow-auto h-[30rem] whitespace-pre-wrap break-all">{@render children()}</pre>
</div>
