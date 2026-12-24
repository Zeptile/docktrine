<script lang="ts">
  // What a change does, in order: numbered, before it's started. Or what
  // someone does themselves, with the command that does it
  import { toast } from "$lib/toast";
  import { Copy } from "lucide-svelte";

  let { steps }: { steps: { text: string; note?: string; command?: string }[] } = $props();

  async function copy(command: string) {
    try {
      await navigator.clipboard.writeText(command);
      toast("Copied the command");
    } catch {
      toast("Couldn't copy: the browser didn't allow it", "error");
    }
  }
</script>

<ol class="space-y-2.5 text-sm">
  {#each steps as s, i (s.text)}
    <li class="flex gap-3">
      <span class="grid place-items-center size-5 shrink-0 rounded-full border text-[11px] tabular-nums text-muted-foreground mt-px" aria-hidden="true">{i + 1}</span>
      <div class="min-w-0">
        <p>{s.text}</p>
        {#if s.note}<p class="text-[13px] text-muted-foreground mt-0.5">{s.note}</p>{/if}
        {#if s.command}
          <p class="mt-1.5 flex items-start gap-1 rounded-md border bg-muted/40 pl-3 pr-1 py-1 font-mono text-[13px]">
            <span class="min-w-0 flex-1 [overflow-wrap:anywhere] select-all py-0.5">{s.command}</span>
            <button type="button" class="p-1.5 shrink-0 text-muted-foreground hover:text-foreground" aria-label="Copy the command: {s.text}" onclick={() => copy(s.command!)}><Copy class="size-3.5" /></button>
          </p>
        {/if}
      </div>
    </li>
  {/each}
</ol>
