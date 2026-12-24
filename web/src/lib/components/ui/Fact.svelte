<script lang="ts">
  import type { Snippet } from "svelte";
  let { label, children }: { label: string; children: Snippet } = $props();
</script>

<div class="min-w-0">
  <dt class="smallcaps mb-0.5">{label}</dt>
  <dd class="space-y-0.5">{@render children()}</dd>
</div>
