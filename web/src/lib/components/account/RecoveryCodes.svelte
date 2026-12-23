<script lang="ts">
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { Check, Copy, Download } from "lucide-svelte";

  // New recovery codes, shown this once
  interface Props {
    codes: string[];
    username?: string;
    ondone: () => void;
  }
  let { codes, username = "", ondone }: Props = $props();
  let copied = $state(false);

  async function copy() {
    try {
      await navigator.clipboard.writeText(codes.join("\n"));
      copied = true;
      setTimeout(() => (copied = false), 2000);
    } catch {
      // Clipboard blocked; the codes stay selectable
    }
  }

  function download() {
    const text = `Docktrine recovery codes for ${username} at ${location.host}\nEach works once after your password, instead of your second factor.\n\n${codes.join("\n")}\n`;
    const url = URL.createObjectURL(new Blob([text], { type: "text/plain" }));
    const a = document.createElement("a");
    a.href = url;
    a.download = `docktrine-recovery-codes-${location.hostname}.txt`;
    a.click();
    URL.revokeObjectURL(url);
  }
</script>

<div class="space-y-3" data-testid="recovery-codes">
  <Alert kind="warning">
    Save these recovery codes now: they aren't shown again. After your password, each signs you in once if you lose your second factor.
  </Alert>
  <ul class="grid grid-cols-[repeat(auto-fit,minmax(11rem,1fr))] gap-x-6 gap-y-1.5 rounded-md border bg-muted/40 px-4 py-3 font-mono text-[13px] select-all">
    {#each codes as c}<li class="whitespace-nowrap">{c}</li>{/each}
  </ul>
  <div class="flex flex-wrap gap-2">
    <Button variant="outline" onclick={download}><Download /> Download</Button>
    <Button variant="outline" onclick={copy}>{#if copied}<Check /> Copied{:else}<Copy /> Copy{/if}</Button>
    <Button onclick={ondone}>I've saved them</Button>
  </div>
</div>
