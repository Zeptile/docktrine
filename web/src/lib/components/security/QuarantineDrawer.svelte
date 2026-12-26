<script lang="ts">
  import { api, ApiError } from "$lib/api";
  import { list } from "$lib/security";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import Steps from "../ui/Steps.svelte";

  let { app, env, nodes, open, close, onchange }: { app: string; env: string; nodes: string[]; open: boolean; close: () => void; onchange: () => Promise<void> } = $props();
  let reason = $state("");
  let working = $state(false);
  let error = $state("");
  let name = $derived(`${app}/${env}`);
  $effect(() => { if (open) { reason = ""; error = ""; } });

  async function put() {
    working = true;
    error = "";
    try {
      const v = await api.apps.putInQuarantine(app, env, reason.trim());
      const away = v.quarantine?.nodes.filter((n) => !n.done).map((n) => n.server) ?? [];
      toast(v.complete ? `${name} is in quarantine` : `${name} isn't in quarantine everywhere yet${away.length ? `: ${list(away)}` : ""}`, v.complete ? undefined : "error");
      close();
    } catch (e) {
      error = e instanceof ApiError ? e.message : "No answer. It may be in quarantine: look again";
    } finally {
      working = false;
      await onchange();
    }
  }
</script>

<Drawer {open} title="Quarantine {name}" subtitle="On {list(nodes)}" onclose={close}>
  <form id="quarantine" class="space-y-6" onsubmit={(e) => { e.preventDefault(); put(); }}>
    <p class="text-sm text-muted-foreground">For an app that may have been taken over: it stops at once, and nothing that tells what happened is lost.</p>
    <Section level={3} title="What happens">
      <Steps steps={[
        { text: "Its hostnames stop answering", note: "The app is down until you lift the quarantine." },
        { text: "Its containers are paused, then taken off every network", note: "Their memory and files stay as they are." },
        { text: "Nothing brings them back", note: "No restart, new replica, deploy, shell, backup or restore. A deploy that runs now is cut short." },
        { text: "You see what it could read", note: "Its secrets, databases and links, to change them." },
      ]} />
    </Section>
    <div>
      <label class="label" for="quarantine-why">Why <span class="text-muted-foreground font-normal">(optional)</span></label>
      <input id="quarantine-why" class="input" placeholder="Odd outgoing traffic" autocomplete="off" bind:value={reason} />
      <p class="hint">For whoever looks at it next.</p>
    </div>
    {#if error}<Alert>{error}</Alert>{/if}
  </form>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    <Button variant="destructive" type="submit" form="quarantine" disabled={working}>{working ? "Stopping it…" : "Put in quarantine"}</Button>
  {/snippet}
</Drawer>
