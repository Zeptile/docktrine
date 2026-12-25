<script lang="ts" generics="T extends string">
  // One of a few that need a sentence each. Short ones are Segments
  interface Option { id: T; label: string; text: string; disabled?: boolean }
  let { legend, options, value = $bindable() }: { legend: string; options: Option[]; value: T } = $props();
  const name = $props.id();
</script>

<fieldset class="space-y-2">
  <legend class="label">{legend}</legend>
  {#each options as o (o.id)}
    <label class="flex items-start gap-2.5 rounded-md border px-3 py-2.5 text-sm {value === o.id ? 'border-brass bg-brass/[0.07]' : 'bg-card'} {o.disabled ? 'opacity-60' : 'cursor-pointer hover:border-foreground/30'}">
      <input type="radio" {name} class="mt-1 accent-[rgb(var(--brass))]" value={o.id} bind:group={value} disabled={o.disabled} />
      <span class="min-w-0"><span class="font-medium">{o.label}</span><span class="block text-[13px] text-muted-foreground">{o.text}</span></span>
    </label>
  {/each}
</fieldset>
