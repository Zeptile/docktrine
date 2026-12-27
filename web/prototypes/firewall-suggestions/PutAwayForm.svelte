<script lang="ts">
  // "Not ours": hides a suggestion for everyone, with the reason
  import { ApiError } from "$lib/api";
  import { toast } from "$lib/toast";
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import { LoaderCircle } from "lucide-svelte";
  import { putAway, type RouteSuggestions, type Suggestion } from "./suggestions";

  let { open, suggestion: s, view, onclose, onsaved }: { open: boolean; suggestion: Suggestion; view: RouteSuggestions; onclose: () => void; onsaved: () => void } = $props();

  let reason = $state("");
  let error = $state<string | null>(null);
  let saving = $state(false);
  $effect(() => {
    if (open) { reason = ""; error = null; }
  });

  async function submit() {
    saving = true;
    error = null;
    try {
      await putAway(view.route_id, s, reason.trim());
      toast(`Rule ${s.rule} is put away on ${view.route_name}`);
      onsaved();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "Couldn't put it away";
    } finally {
      saving = false;
    }
  }
</script>

<Drawer {open} title="Not ours: rule {s.rule} {s.path ? `under ${s.path}` : 'all over the route'}" subtitle="On {view.route_name}" {onclose}>
  <form id="put-away-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); submit(); }}>
    <p class="text-sm">Hides this suggestion for everyone, with your name and reason. It comes back by itself only if it covers a new path.</p>
    <div>
      <label class="label" for="put-away-reason">Why it isn't the app's</label>
      <input id="put-away-reason" class="input" bind:value={reason} maxlength="500" required placeholder="A scanner tries it" />
    </div>
    <p class="footnote">The firewall doesn't change: {view.mode === "block" ? "it keeps refusing these requests" : view.mode === "detect" ? "it keeps logging these requests, and refuses them in block" : "it's off on this route"}.{#if s.answer === "likely" && view.mode === "block"}{" "}Its alert closes once nothing else is likely on this route.{/if}</p>
    {#if error}<Alert>{error}</Alert>{/if}
  </form>
  {#snippet actions()}
    <Button variant="outline" onclick={onclose}>Back</Button>
    <Button type="submit" form="put-away-form" disabled={saving || !reason.trim()}>{#if saving}<LoaderCircle class="animate-spin" />{/if} {saving ? "Putting away…" : "Put away"}</Button>
  {/snippet}
</Drawer>
