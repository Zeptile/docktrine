<script lang="ts">
  // The places a copy is in, each with its lamp, and why where it isn't
  import State from "$lib/components/ui/State.svelte";
  import type { Level } from "$lib/components/ui/state";
  let { places }: { places: { name: string; level: Level; note?: string }[] } = $props();
</script>

<ul class="flex flex-wrap gap-x-4 gap-y-1">
  {#each places as p (p.name)}<li class="min-w-0"><State level={p.level} text={p.name} note={p.note} /></li>{/each}
</ul>
