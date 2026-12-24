<script lang="ts">
  // The search field above a list, as on the Routes page
  import { Search } from "lucide-svelte";
  let { value = $bindable(""), label, placeholder = label, class: className = "" }: { value?: string; label: string; placeholder?: string; class?: string } = $props();
</script>

<div class="relative grow basis-56 max-w-md {className}">
  <Search class="absolute left-3 top-1/2 -translate-y-1/2 size-4 text-muted-foreground pointer-events-none" aria-hidden="true" />
  <input type="search" bind:value class="input h-9 pl-9" {placeholder} aria-label={label} autocomplete="off" spellcheck="false" />
</div>
