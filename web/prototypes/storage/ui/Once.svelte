<script lang="ts">
  // Secrets that are shown this once, to copy
  import { copy } from "$lib/copy";
  import { Copy } from "lucide-svelte";
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  let { values, why = "Copy it now: it isn't shown again." }: { values: { label: string; value: string }[]; why?: string } = $props();
</script>

<div class="space-y-5">
  <Alert kind="warning">{why}</Alert>
  {#each values as v (v.label)}
    <div>
      <p class="label">{v.label}</p>
      <div class="flex items-start gap-2">
        <p class="min-w-0 flex-1 rounded-md border bg-muted/40 px-3 py-2 font-mono text-[13px] break-all select-all">{v.value}</p>
        <Button variant="outline" onclick={() => copy(v.value, `the ${v.label.toLowerCase()}`)} aria-label="Copy the {v.label.toLowerCase()}"><Copy /> Copy</Button>
      </div>
    </div>
  {/each}
</div>
