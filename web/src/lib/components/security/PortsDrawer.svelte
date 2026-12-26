<script lang="ts">
  // Closing a node's own ports to its containers, the report first
  import { api, ApiError, type NodePortsReport, type NodePortsResult } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { count, list } from "$lib/security";
  import { canEverywhere } from "$lib/session";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Loading from "../ui/Loading.svelte";
  import Section from "../ui/Section.svelte";
  import Steps from "../ui/Steps.svelte";
  import Report from "./PortsReport.svelte";

  const SECONDS = 10;
  // local: the machine Docktrine runs on, whose agent is the gateway's
  let { node, closed, local, open, close, onchange }: { node: string; closed: boolean; local: boolean; open: boolean; close: () => void; onchange: () => Promise<void> } = $props();
  let busy = $state<"" | "watching" | "switching">("");
  let report = $state.raw<NodePortsReport | null>(null);
  let result = $state.raw<NodePortsResult | null>(null);
  let error = $state("");
  // Whether its agent can close them; not known without the right to see
  // the network, and then the API says
  let agent = $state<boolean | undefined>();
  $effect(() => {
    node;
    if (open) return;
    report = result = null;
    error = "";
  });
  $effect(() => {
    if (!open || !$canEverywhere("network.view")) return;
    const n = node;
    api.network.get().then((v) => { if (n === node) agent = local ? v.enabled : v.members.some((m) => m.server === n); }, () => {});
  });

  let cut = $derived(report?.connections.filter((c) => !c.open).length ?? 0);
  // A connection there was, or no way to tell
  let risky = $derived(!!report && (cut > 0 || report.seconds === 0));

  async function sample() {
    const n = node;
    busy = "watching";
    error = "";
    report = result = null;
    try {
      const r = await api.servers.hostPorts(n, SECONDS);
      if (open && n === node) report = r;
    } catch (e) {
      if (open && n === node) error = `Couldn't make the report: ${e instanceof ApiError ? e.message : "no answer"}`;
    } finally {
      busy = "";
    }
  }

  async function set(to: boolean) {
    const n = node;
    busy = "switching";
    error = "";
    try {
      const r = await api.servers.setHostPorts(n, to);
      report = null;
      if (r.warnings.length && open) result = r;
      else {
        toast(`The own ports of ${n} are ${r.closed ? "closed" : "open"}${r.closed && r.checked.length ? `. Still reached: ${list(r.checked)}` : ""}`);
        if (open) close();
      }
    } catch (e) {
      error = e instanceof ApiError ? e.message : "No answer. They may have changed: look again";
    } finally {
      busy = "";
    }
    await onchange();
  }

  async function reopen() {
    if (await confirmAction({ title: `Open ${node}'s own ports?`, message: "Every container there can open what listens on the node itself again, and a cloud's metadata addresses.", confirmLabel: "Open the ports", danger: true })) await set(false);
  }
</script>

<Drawer {open} title="The node's own ports" subtitle={node} onclose={close}>
  <div class="space-y-6">
    <p class="text-sm text-muted-foreground">
      {closed ? "Closed: containers can't open what listens on the node itself, but for what their app declares with host_ports." : "Containers can open what listens on the node itself. See who does before you close them: what isn't declared is cut off."}
    </p>
    {#if result}
      <Alert kind="success">The node's own ports are {result.closed ? "closed" : "open"}{result.closed && result.checked.length ? `. Still reached: ${list(result.checked)}` : ""}</Alert>
      {#each result.warnings as w (w)}<Alert kind="warning">{w}</Alert>{/each}
    {/if}
    {#if busy === "watching"}<Loading label="Watching for {SECONDS} s" />
    {:else if report}<Report {report} onclose={() => (report = null)} />{/if}
    {#if !closed}
      <Section level={3} title="How they close">
        <Steps steps={[
          { text: "The node's agent closes them on trial", note: "Nothing restarts." },
          { text: "Docktrine checks that it, the load balancer and private services still get through" },
          { text: "If not, they open again", note: "By themselves after 90 seconds, also when Docktrine can't reach the node any more." },
        ]} />
      </Section>
      {#if cut}<Alert kind="warning">{count(cut, "connection")} would be cut off. Add the lines above to each docktrine.yaml and deploy first, to keep them.</Alert>
      {:else if risky}<Alert kind="warning">Who connects couldn't be seen, so closing them may cut something off.</Alert>{/if}
      {#if agent === false}<Alert kind="warning">Only a node on the private network can close them.</Alert>{/if}
    {/if}
    {#if error}<Alert>{error}</Alert>{/if}
  </div>
  {#snippet actions()}
    {#if closed}
      <Button variant="ghost" class="text-destructive hover:text-destructive" onclick={reopen} disabled={!!busy}>{busy === "switching" ? "Opening…" : "Open them"}</Button>
      <Button onclick={sample} disabled={!!busy}>See who connects</Button>
    {:else}
      <Button variant="outline" onclick={close}>{result ? "Close" : "Cancel"}</Button>
      {#if report}
        <Button variant={risky ? "destructive" : "default"} disabled={agent === false || !!busy} onclick={() => set(true)}>{busy === "switching" ? "Closing…" : "Close the ports"}</Button>
      {:else}<Button onclick={sample} disabled={!!busy}>{busy === "switching" ? "Closing…" : "See who connects"}</Button>{/if}
    {/if}
  {/snippet}
</Drawer>
