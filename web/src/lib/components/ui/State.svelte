<script lang="ts">
  // A lamp and a word, coloured when it isn't fine, with a second line
  import { lamp, tone, type Level } from "./state";
  let { level, text, note = "" }: { level: Level; text: string; note?: string } = $props();
</script>

<span class="inline-flex items-center gap-2 {tone[level]}"><span class="light {lamp[level]}"></span>{text}</span>
{#if note}<span class="block text-[12px] text-muted-foreground max-w-sm">{note}</span>{/if}
