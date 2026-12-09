<script lang="ts">
  import Button from "../ui/Button.svelte";
  import { Copy, Check } from "lucide-svelte";

  interface Props {
    url: string;
    who: string;
    reset?: boolean;
    ondone?: () => void;
  }
  let { url, who, reset = false, ondone }: Props = $props();
  let copied = $state(false);

  async function copy() {
    try {
      await navigator.clipboard.writeText(url);
      copied = true;
    } catch {
      // Clipboard blocked; the link stays selectable
    }
  }
</script>

<div class="rounded-lg border-2 border-brass/60 bg-card p-4">
  <h3 class="font-semibold">{reset ? "New password link" : "Invite link"} for {who}</h3>
  <p class="text-[13px] text-muted-foreground mt-0.5 mb-3">
    Send it to them privately. It works once, for the next 7 days, and isn't shown again.
  </p>
  <div class="flex flex-wrap gap-2">
    <input readonly value={url} aria-label="Invite link" class="input h-9 font-mono text-[12.5px] flex-1 min-w-56" onfocus={(e) => e.currentTarget.select()} />
    <Button size="sm" class="h-9" onclick={copy}>
      {#if copied}<Check /> Copied{:else}<Copy /> Copy link{/if}
    </Button>
    {#if ondone}<Button size="sm" variant="ghost" class="h-9" onclick={ondone}>Done</Button>{/if}
  </div>
</div>
