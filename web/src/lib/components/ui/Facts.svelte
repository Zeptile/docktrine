<script lang="ts">
  // Up to four things about something now: a plate at the top of a detail
  // page, or bare, two beside each other, in a drawer
  import type { Snippet } from "svelte";
  let { bare = false, children }: { bare?: boolean; children: Snippet } = $props();
</script>

<dl class="grid text-sm {bare ? 'grid-cols-2 gap-x-6 gap-y-3' : 'riveted px-4 sm:px-6 py-4 gap-x-8 gap-y-4 sm:grid-cols-2 lg:grid-cols-4'}">{@render children()}</dl>
