<script lang="ts">
  // What a change does, in order: numbered, before it's started
  let { steps }: { steps: { text: string; note?: string }[] } = $props();
</script>

<ol class="space-y-2.5 text-sm">
  {#each steps as s, i (s.text)}
    <li class="flex gap-3">
      <span class="grid place-items-center size-5 shrink-0 rounded-full border text-[11px] tabular-nums text-muted-foreground mt-px" aria-hidden="true">{i + 1}</span>
      <div class="min-w-0">
        <p>{s.text}</p>
        {#if s.note}<p class="text-[13px] text-muted-foreground mt-0.5">{s.note}</p>{/if}
      </div>
    </li>
  {/each}
</ol>
