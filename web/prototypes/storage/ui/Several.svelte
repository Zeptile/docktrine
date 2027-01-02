<script lang="ts">
  // As many as wanted of a few that need a sentence each. Of which only one,
  // that's Choice
  interface Option { id: string; label: string; text: string; disabled?: boolean }
  let { legend, options, value = $bindable() }: { legend: string; options: Option[]; value: string[] } = $props();
</script>

<fieldset class="space-y-2">
  <legend class="label">{legend}</legend>
  {#each options as o (o.id)}
    <label class="flex items-start gap-2.5 rounded-md border px-3 py-2.5 text-sm {value.includes(o.id) ? 'border-brass bg-brass/[0.07]' : 'bg-card'} {o.disabled ? 'opacity-60' : 'cursor-pointer hover:border-foreground/30'}">
      <input type="checkbox" class="mt-1 accent-[rgb(var(--brass))]" value={o.id} bind:group={value} disabled={o.disabled} />
      <span class="min-w-0"><span class="font-medium [overflow-wrap:anywhere]">{o.label}</span><span class="block text-[13px] text-muted-foreground [overflow-wrap:anywhere]">{o.text}</span></span>
    </label>
  {/each}
</fieldset>
