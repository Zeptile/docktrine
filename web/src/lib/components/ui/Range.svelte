<script lang="ts" generics="T extends number">
  // How far back a chart goes, beside its section's title
  let { ranges, value = $bindable() }: { ranges: { value: T; label: string }[]; value: T } = $props();
</script>

<div class="flex gap-1 text-[13px]" role="group" aria-label="Time range">
  {#each ranges as r (r.value)}
    <button class="px-2.5 h-7 rounded-md {value === r.value ? 'brass-fill font-medium' : 'text-muted-foreground hover:text-foreground hover:bg-muted'}" aria-pressed={value === r.value} onclick={() => (value = r.value)}>{r.label}</button>
  {/each}
</div>
