<script lang="ts">
  // An error, with a way to try again when nothing could be loaded
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import { RotateCcw } from "lucide-svelte";

  let { error, retry }: { error: string; retry?: () => void } = $props();
</script>

<Alert class="mb-6">
  {error}
  {#if retry}<div class="mt-2"><Button size="sm" variant="outline" onclick={retry}><RotateCcw /> Try again</Button></div>{/if}
</Alert>
