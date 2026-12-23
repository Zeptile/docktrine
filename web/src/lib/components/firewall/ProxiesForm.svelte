<script lang="ts">
  // The proxies in front of the gateway (lb settings' trusted_proxies).
  import { api, ApiError, type LBSettings } from "$lib/api";
  import { toast } from "$lib/toast";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { LoaderCircle } from "lucide-svelte";

  let { open, settings, onclose, onsaved }: { open: boolean; settings: LBSettings; onclose: () => void; onsaved: () => void } = $props();

  let text = $state("");
  // The list as the server would save it, once checked
  let next = $state<string[] | null>(null);
  let error = $state<string | null>(null);
  let saving = $state(false);

  $effect(() => {
    if (!open) return;
    text = (settings.trusted_proxies ?? []).join("\n");
    next = null;
    error = null;
  });

  async function submit() {
    saving = true;
    error = null;
    try {
      const dry = !next;
      const s = await api.lb.updateSettings({ trusted_proxies: text.split(/[\s,]+/).filter(Boolean) }, dry);
      if (dry) {
        next = s.trusted_proxies ?? [];
      } else {
        toast("The trusted proxies are changed");
        onsaved();
      }
    } catch (e) {
      next = null;
      error = e instanceof ApiError ? e.message : "Couldn't change the trusted proxies";
    } finally {
      saving = false;
    }
  }
</script>

<Drawer {open} title="Trusted proxies" subtitle="A CDN or another proxy in front of the gateway" {onclose}>
  <form id="proxies-form" class="space-y-4" onsubmit={(e) => { e.preventDefault(); submit(); }} oninput={() => (next = null)}>
    <div>
      <label class="label" for="tp-list">Its addresses and networks, one per line</label>
      <textarea id="tp-list" class="input font-mono h-40 py-2" bind:value={text} placeholder="None" spellcheck="false"></textarea>
    </div>
    <p class="text-[13px] text-muted-foreground">
      On connections from these, the visitor's address is taken from X-Forwarded-For: for rate limits, the firewall's events, routes' allowed and denied addresses, and what backends get.
      List only the proxy's own: anyone there can claim to be any visitor.
    </p>
    {#if error}<Alert>{error}</Alert>{/if}
    {#if next}
      <Alert kind="success">
        <div data-testid="proxies-plan">
          {#if next.join() === (settings.trusted_proxies ?? []).join()}Nothing changes.
          {:else if !next.length}No proxy will be trusted: a visitor is whoever connects to the gateway.
          {:else}The gateway will trust <strong>{next.join(", ")}</strong>.{/if}
        </div>
      </Alert>
    {/if}
  </form>
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="proxies-form" disabled={saving || (next !== null && next.join() === (settings.trusted_proxies ?? []).join())}>
        {#if saving}<LoaderCircle class="animate-spin" />{/if}
        {next ? "Apply" : "Check"}
      </Button>
    </div>
  {/snippet}
</Drawer>
