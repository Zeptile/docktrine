<script lang="ts">
  // A user's new password, shown this once
  import type { NewDatabasePassword } from "$lib/api";
  import { toast } from "$lib/toast";
  import { Copy } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";

  let { made, server }: { made: NewDatabasePassword; server: string } = $props();
  let shown = $derived([...(made.url ? [{ label: "Connection string", value: made.url }] : []), { label: "Password", value: made.password }]);

  async function copy(label: string, value: string) {
    try {
      await navigator.clipboard.writeText(value);
      toast(`Copied the ${label.toLowerCase()}`);
    } catch {
      toast("Couldn't copy: the browser didn't allow it", "error");
    }
  }
</script>

<div class="space-y-5" data-testid="new-password">
  <Alert kind="warning">Copy it now: it isn't shown again. Docktrine doesn't keep it.</Alert>
  {#each shown as s (s.label)}
    <div>
      <p class="label">{s.label}</p>
      <div class="flex items-start gap-2">
        <p class="min-w-0 flex-1 rounded-md border bg-muted/40 px-3 py-2 font-mono text-[13px] break-all select-all">{s.value}</p>
        <Button variant="outline" onclick={() => copy(s.label, s.value)} aria-label="Copy the {s.label.toLowerCase()}"><Copy /> Copy</Button>
      </div>
    </div>
  {/each}
  <p class="text-[13px] text-muted-foreground border-t pt-4">
    {#if made.url}The address works on the private network: on a device that is on it, or through <code>docktrine connect {server}</code>. Both take the permission to connect to databases.
    {:else}{server} has no address yet: it gets one when it restarts with the private network on.{/if}
  </p>
</div>
