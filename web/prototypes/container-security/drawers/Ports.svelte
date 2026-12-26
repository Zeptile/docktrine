<script lang="ts">
  // Closing a node's own ports, the report first. It comes over from the
  // node's drawer under Network, report and all.
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Report from "$lib/components/network/NodePortsReport.svelte";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import type { Machine } from "../data";
  import { count } from "../security";

  let { machine: m, open, close }: { machine: Machine; open: boolean; close: () => void } = $props();
  let sampled = $state<"" | "watching" | "done">("");
  $effect(() => { if (!open) sampled = ""; });
  const empty = $derived({ node: m.name, closed: m.closed, seconds: 10, left_out: [], connections: [], manifest: [], host_network: [], warnings: [] });
  let report = $derived(m.report ?? empty);
  let cut = $derived(report.connections.filter((c) => !c.open).length);

  function sample() {
    sampled = "watching";
    setTimeout(() => sampled === "watching" && (sampled = "done"), 600);
  }
  async function reopen() {
    if (await confirmAction({ title: `Open ${m.name}'s own ports?`, message: "Every container there can open what listens on the node itself again, and a cloud's metadata addresses.", confirmLabel: "Open the ports", danger: true })) { close(); toast(`The own ports of ${m.name} are open`); }
  }
</script>

<Drawer {open} title="The node's own ports" subtitle={m.name} onclose={close}>
  <div class="space-y-6">
    <p class="text-sm text-muted-foreground">
      {m.closed ? "Closed: containers can't open what listens on the node itself, but for what their app declares with host_ports." : "Containers can open what listens on the node itself. See who does before you close them: what isn't declared is cut off."}
    </p>
    {#if sampled === "watching"}<Loading label="Watching for 10 s" />
    {:else if sampled === "done"}<Report {report} onclose={() => (sampled = "")} />{/if}
    {#if !m.closed}
      <Section level={3} title="How they close">
        <Steps steps={[
          { text: "The node's agent closes them on trial", note: "Nothing restarts." },
          { text: "Docktrine checks that it, the load balancer and private services still get through" },
          { text: "If not, they open again", note: "By themselves after 90 seconds, also when Docktrine can't reach the node any more." },
        ]} />
      </Section>
      {#if sampled === "done" && cut}<Alert kind="warning">{count(cut, "connection")} would be cut off. Add the lines above to each docktrine.yaml and deploy first, to keep them.</Alert>{/if}
      {#if !m.agent}<Alert kind="warning">Only a node on the private network can close them.</Alert>{/if}
    {/if}
  </div>
  {#snippet actions()}
    {#if m.closed}
      <Button variant="ghost" class="text-destructive hover:text-destructive" onclick={reopen}>Open them</Button>
      <Button onclick={sample} disabled={sampled === "watching"}>See who connects</Button>
    {:else}
      <Button variant="outline" onclick={close}>Cancel</Button>
      {#if sampled === "done"}
        <Button variant={cut ? "destructive" : "default"} disabled={!m.agent} onclick={() => { close(); toast(`The own ports of ${m.name} are closed. Still reached: Docker, the ingress`); }}>Close the ports</Button>
      {:else}<Button onclick={sample} disabled={sampled === "watching"}>See who connects</Button>{/if}
    {/if}
  {/snippet}
</Drawer>
