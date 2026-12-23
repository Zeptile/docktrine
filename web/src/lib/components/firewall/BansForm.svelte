<script lang="ts">
  // When visitors are banned (lb settings' bans). Checked first (dry run),
  // then applied.
  import { api, ApiError, type BanSettings, type LBSettings } from "$lib/api";
  import { toast } from "$lib/toast";
  import Drawer from "../ui/Drawer.svelte";
  import Button from "../ui/Button.svelte";
  import Alert from "../ui/Alert.svelte";
  import { LoaderCircle } from "lucide-svelte";
  import { describeBans, fromForm, toForm, type BanForm } from "./bans";

  let { open, bans, settings, onclose, onsaved }: { open: boolean; bans: BanSettings; settings: LBSettings; onclose: () => void; onsaved: () => void } = $props();

  let form = $state<BanForm>({ enabled: false, hits: 20, window: "", first: "", longest: "", allow: "", own: false });
  // The settings as the server would save them, once checked
  let next = $state<BanSettings | null>(null);
  let error = $state<string | null>(null);
  let saving = $state(false);
  let same = $derived(next !== null && JSON.stringify(next) === JSON.stringify(bans));

  // Only as it opens: the page reloads the bans under it
  let was = false;
  $effect(() => {
    if (open && !was) {
      form = toForm(bans);
      next = null;
      error = null;
    }
    was = open;
  });

  async function submit() {
    error = null;
    const change = fromForm(form);
    if (typeof change === "string") {
      error = change;
      return;
    }
    saving = true;
    try {
      const dry = !next;
      const s = await api.lb.updateSettings({ bans: change }, dry);
      if (dry) {
        next = s.bans;
      } else {
        toast(s.bans.enabled ? "Bans are on, as set" : "Bans are off");
        onsaved();
      }
    } catch (e) {
      next = null;
      error = e instanceof ApiError ? e.message : "Couldn't change the bans";
    } finally {
      saving = false;
    }
  }
</script>

<Drawer {open} title="Bans" subtitle="Refuse visitors who keep hitting rate limits and firewall blocks" {onclose}>
  <form id="bans-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); submit(); }} oninput={() => (next = null)}>
    <label class="flex items-start gap-2.5 text-sm">
      <input type="checkbox" class="mt-1" bind:checked={form.enabled} />
      <span><span class="font-medium">Ban visitors</span><span class="block text-[13px] text-muted-foreground">Off, nobody is refused, not even those banned now.</span></span>
    </label>
    <div class="grid grid-cols-2 gap-4">
      <div>
        <label class="label" for="ban-hits">Refused requests</label>
        <input id="ban-hits" type="number" min="2" max="10000" class="input" bind:value={form.hits} />
      </div>
      <div>
        <label class="label" for="ban-window">Within</label>
        <input id="ban-window" class="input font-mono" bind:value={form.window} placeholder="10m" />
      </div>
      <div>
        <label class="label" for="ban-first">First ban</label>
        <input id="ban-first" class="input font-mono" bind:value={form.first} placeholder="10m" />
      </div>
      <div>
        <label class="label" for="ban-longest">Longest ban</label>
        <input id="ban-longest" class="input font-mono" bind:value={form.longest} placeholder="24h" />
      </div>
    </div>
    <p class="text-[13px] text-muted-foreground">Each ban is twice as long as the last, until a visitor goes a week without one. Requests that were only logged don't count.</p>
    <div>
      <label class="label" for="ban-allow">Never refuse, one per line</label>
      <textarea id="ban-allow" class="input font-mono h-28 py-2" bind:value={form.allow} placeholder="Your own address, an office, a monitor" spellcheck="false"></textarea>
      <p class="text-[13px] text-muted-foreground mt-1.5">Addresses and networks. Private addresses, the WireGuard network and trusted proxies never are either.</p>
    </div>
    <label class="flex items-start gap-2.5 text-sm">
      <input type="checkbox" class="mt-1" bind:checked={form.own} />
      <span><span class="font-medium">On Docktrine's own hostnames too</span><span class="block text-[13px] text-muted-foreground">A wrong ban can then lock you out of this page. On the server, <span class="font-mono">docktrine lb unban</span> lifts it.</span></span>
    </label>
    {#if !settings.trusted_proxies?.length}
      <p class="text-[13px] text-muted-foreground" data-testid="bans-proxies">Behind a CDN or another proxy, every visitor has its address, and one bad visitor gets all of them banned: list it under Trusted proxies first.</p>
    {/if}
    {#if error}<Alert>{error}</Alert>{/if}
    {#if next}
      <Alert kind="success">
        <div data-testid="bans-plan">
          {#if same}Nothing changes.
          {:else if !next.enabled}Bans will be off: nobody is refused.
          {:else}{describeBans(next)}
            {#if next.allow.length}Never refused: <strong class="break-words">{next.allow.join(", ")}</strong>.{/if}
            {#if next.own_hostnames}Docktrine's own hostnames refuse them too.{/if}{/if}
        </div>
      </Alert>
    {/if}
  </form>
  {#snippet footer()}
    <div class="flex justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="bans-form" disabled={saving || same}>
        {#if saving}<LoaderCircle class="animate-spin" />{/if}
        {next ? "Apply" : "Check"}
      </Button>
    </div>
  {/snippet}
</Drawer>
