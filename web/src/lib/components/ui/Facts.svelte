<script lang="ts">
  // The top of a detail page: up to four things about it now, on one plate
  import type { Snippet } from "svelte";
  let { children }: { children: Snippet } = $props();
</script>

<dl class="riveted px-4 sm:px-6 py-4 grid gap-x-8 gap-y-4 sm:grid-cols-2 lg:grid-cols-4 text-sm">{@render children()}</dl>
