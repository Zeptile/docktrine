<script lang="ts">
  // A lamp and a word, coloured when it isn't fine, with a second line
  import { lamp, tone, type Level } from "./state";
  let { level, text, note = "" }: { level: Level; text: string; note?: string } = $props();
</script>

<!-- The lamp stays at the first line of a long text, and the empty character lines the text up with what's beside it -->
<span class="inline-flex items-start gap-2 {tone[level]}"><span class="lamp shrink-0 inline-flex items-center"><span class="light {lamp[level]}"></span></span><span class="min-w-0 [overflow-wrap:anywhere]">{text}</span></span>
{#if note}<span class="block text-[12px] text-muted-foreground max-w-sm">{note}</span>{/if}

<style>
  .lamp::before {
    content: "\200b";
  }
</style>
