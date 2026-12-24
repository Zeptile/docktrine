<script lang="ts">
  // The end of a drawer: Cancel, then the button that does it
  import Button from "$lib/components/ui/Button.svelte";
  import { toast } from "$lib/toast";
  let { cancel, label, danger = false, disabled = false, says }: { cancel: string; label: string; danger?: boolean; disabled?: boolean; says: string } = $props();
</script>

<div class="flex flex-wrap justify-end gap-2">
  <Button variant="outline" href={cancel}>Cancel</Button>
  <Button variant={danger ? "destructive" : "default"} {disabled} onclick={() => { location.hash = cancel; toast(says); }}>{label}</Button>
</div>
