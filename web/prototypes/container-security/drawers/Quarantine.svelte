<script lang="ts">
  import Button from "$lib/components/ui/Button.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import { toast } from "$lib/toast";
  import { nameOf, type Env } from "../data";
  import { list } from "../security";
  let { env, open, close }: { env: Env; open: boolean; close: () => void } = $props();
  let reason = $state("");
  let name = $derived(nameOf(env));
</script>

<Drawer {open} title="Quarantine {name}" subtitle="On {list(env.nodes.map((n) => n.node))}" onclose={close}>
  <div class="space-y-6">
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
      <label class="label" for="why">Why <span class="text-muted-foreground font-normal">(optional)</span></label>
      <input id="why" class="input" placeholder="Odd outgoing traffic" bind:value={reason} />
      <p class="hint">For whoever looks at it next.</p>
    </div>
  </div>
  {#snippet actions()}
    <Button variant="outline" onclick={close}>Cancel</Button>
    <Button variant="destructive" onclick={() => { close(); toast(`${name} is in quarantine`); }}>Put in quarantine</Button>
  {/snippet}
</Drawer>
