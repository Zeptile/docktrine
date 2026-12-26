<script lang="ts">
  // One node, opened from the table: its connection, its apps' isolation
  // with the report to read first, who connects to its own ports, with the switch that closes them, its key, and leaving the network. Answers
  // show here: a toast would be behind the drawer.
  import { api, ApiError, type IsolationReport, type NodePortsReport } from "$lib/api";
  import { bytes, timeAgo } from "$lib/format";
  import { can, canEverywhere } from "$lib/session";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import { ref } from "../links/util";
  import Report from "./IsolationReport.svelte";
  import PortsReport from "./NodePortsReport.svelte";
  import { light, statusHelp, tone, type NodeRow } from "./util";
  import { KeyRound, LogOut, ScanSearch } from "lucide-svelte";
  import Section from "../ui/Section.svelte";

  const SECONDS = 10;

  let { node, on, onclose, onchange }: { node?: NodeRow; on: boolean; onclose: () => void; onchange: () => Promise<void> } = $props();

  type Busy = "" | "saving" | "rotating" | "leaving" | "sampling" | "ports" | "switching" | "closing";
  let busy = $state<Busy>("");
  let notes = $state<{ kind: "success" | "warning" | "error"; text: string }[]>([]);
  let report = $state<IsolationReport | null>(null);
  let ports = $state<NodePortsReport | null>(null);

  let m = $derived(node?.member);
  let manageNetwork = $derived($canEverywhere("network.manage"));
  // The node's agent closes its ports; the machine Docktrine runs on has the
  // gateway's
  let hasAgent = $derived(!!m || (on && !!node?.server?.host.startsWith("unix://")));
  let manageNode = $derived(!!node?.server && $can("servers.manage", { server: node.name }));

  // Another node, or closed: nothing carries over
  let name = $derived(node?.name);
  $effect(() => {
    name;
    notes = [];
    report = null;
    ports = null;
  });

  // Runs one change; what it says is dropped if another node is open by then
  async function run(what: Busy, fallback: string, change: (node: string) => Promise<typeof notes>) {
    const target = node!.name;
    busy = what;
    notes = [];
    let said: typeof notes;
    try {
      said = await change(target);
    } catch (e) {
      said = [{ kind: "error", text: e instanceof ApiError ? e.message : fallback }];
    }
    await onchange();
    busy = "";
    if (name === target) notes = said;
  }

  function setIntermittent(intermittent: boolean) {
    return run("saving", "Couldn't save", async (n) => {
      await api.network.set(n, intermittent);
      return [];
    });
  }

  async function rotate() {
    const ok = await confirmAction({
      title: `Give ${name} a new key?`,
      message:
        m!.status === "up"
          ? `${name} makes a new key and switches to it, and the gateway swaps its peer. Its address and routes stay. With no handshake on the new key within two minutes, both go back to the old one.`
          : `${name} is ${m!.status}, so its agent can't be reached now. The rotation waits, and runs after its next handshake.`,
      confirmLabel: "Rotate key",
    });
    if (!ok) return;
    await run("rotating", "The rotation failed", async (n) => {
      const after = await api.network.rotate(n);
      return [{ kind: "success", text: after.rotation === "pending" ? `${n}'s key rotates after its next handshake` : `${n} has a new key` }];
    });
  }

  async function leave() {
    const ok = await confirmAction({
      title: `Move ${name} off the network?`,
      message: `Docktrine checks SSH at ${name}'s old address, puts its ingress and routes back, then removes its peer from the gateway and docktrine-wg from the node.`,
      confirmLabel: "Leave the network",
      danger: true,
    });
    if (!ok) return;
    await run("leaving", "Couldn't leave", async (n) => {
      await api.network.leave(n);
      toast(`${n} left the network`);
      if (name === n) onclose();
      return [];
    });
  }

  async function sample() {
    const target = name!;
    busy = "sampling";
    notes = [];
    report = null;
    try {
      const r = await api.servers.isolation(target, SECONDS);
      if (name === target) report = r;
    } catch (e) {
      if (name === target) notes = [{ kind: "error", text: `Couldn't make the report: ${e instanceof ApiError ? e.message : "no answer"}` }];
    } finally {
      busy = "";
    }
  }

  async function samplePorts() {
    const target = name!;
    busy = "ports";
    notes = [];
    ports = null;
    try {
      const r = await api.servers.hostPorts(target, SECONDS);
      if (name === target) ports = r;
    } catch (e) {
      if (name === target) notes = [{ kind: "error", text: `Couldn't make the report: ${e instanceof ApiError ? e.message : "no answer"}` }];
    } finally {
      busy = "";
    }
  }

  async function switchIsolation() {
    const isolate = !node!.server!.isolated;
    const found = report?.talks.length;
    const ok = await confirmAction({
      title: isolate ? `Isolate the apps on ${name}?` : `Turn isolation off on ${name}?`,
      message: isolate
        ? `Its apps leave the network they all share, with no restart, and reach other apps only by the links they declare. ${
            !report || report.seconds === 0 ? "Check the traffic first to see what would break."
            : found ? `The report found ${found} connection${found === 1 ? "" : "s"} outside declared links: they're cut off.`
            : "The report found nothing that would break."
          }`
        : "Its apps join the shared network again and can reach each other without declaring it. Declared links keep their rules.",
      confirmLabel: isolate ? "Isolate" : "Turn off",
      danger: isolate,
    });
    if (!ok) return;
    await run("switching", "Couldn't switch it", async (n) => {
      const r = await api.servers.setIsolation(n, isolate);
      report = null;
      const moved = r.moved.length ? `, ${r.moved.length} container${r.moved.length === 1 ? "" : "s"} moved` : "";
      return [
        { kind: "success", text: `Isolation is ${r.isolated ? "on" : "off"}${moved}` },
        ...(r.redeploy.length ? [{ kind: "warning" as const, text: `Deploy again to isolate them too: ${r.redeploy.map(ref).join(", ")}` }] : []),
        ...r.warnings.map((text) => ({ kind: "warning" as const, text })),
      ];
    });
  }

  async function switchPorts() {
    const close = !node!.server!.ports_closed;
    const cut = ports?.connections.filter((c) => !c.open).length;
    const ok = await confirmAction({
      title: close ? `Close ${name}'s own ports?` : `Open ${name}'s own ports?`,
      message: close
        ? `Containers there can no longer open what listens on the node itself, but for the ports their app declares. Nothing restarts, and if Docktrine or the load balancer stops reaching the node, they open again. ${
            !ports || ports.seconds === 0 ? "Check who connects first to see what would break."
            : cut ? `The report found ${cut} connection${cut === 1 ? "" : "s"} that would be cut off.`
            : "The report found nothing that would break."
          }`
        : "Every container there can open what listens on the node itself again, and a cloud's metadata addresses.",
      confirmLabel: close ? "Close the ports" : "Open the ports",
      danger: true,
    });
    if (!ok) return;
    await run("closing", "Couldn't switch them", async (n) => {
      const r = await api.servers.setHostPorts(n, close);
      ports = null;
      return [
        { kind: "success", text: r.closed ? `The node's own ports are closed${r.checked.length ? `. Still reached: ${r.checked.join(", ")}` : ""}` : "The node's own ports are open" },
        ...r.warnings.map((text) => ({ kind: "warning" as const, text })),
      ];
    });
  }
</script>

<Drawer open={!!node} title={node?.name ?? ""} subtitle={m ? m.address : "Not on the network"} {onclose}>
  {#if node}
    <div class="space-y-7" data-testid="node-drawer">
      {#if notes.length}
        <div class="space-y-2" data-testid="notes">{#each notes as x}<Alert kind={x.kind}>{x.text}</Alert>{/each}</div>
      {/if}

      {#if m}
        <Section title="Connection" level={3}>
          <p class="text-sm">
            <span class="inline-flex items-center gap-2"><span class="light {light(m.status)}"></span><span class="font-medium {tone(m.status)}">{m.status}</span></span>
            <span class="text-muted-foreground ml-1.5">{statusHelp[m.status]}</span>
          </p>
          <dl class="mt-4 grid grid-cols-2 gap-x-6 gap-y-3 text-sm">
            <div>
              <dt class="text-[13px] text-muted-foreground">Last handshake</dt>
              <dd class="mt-0.5" title={m.last_handshake_at ? new Date(m.last_handshake_at).toLocaleString() : undefined}>{m.last_handshake_at ? timeAgo(m.last_handshake_at) : "never"}</dd>
            </div>
            <div class="min-w-0">
              <dt class="text-[13px] text-muted-foreground">Connects from</dt>
              <dd class="mt-0.5 font-mono text-[13px] break-all">{m.endpoint || "—"}</dd>
            </div>
            <div>
              <dt class="text-[13px] text-muted-foreground">Received</dt>
              <dd class="mt-0.5 tabular-nums">{bytes(m.rx_bytes)}</dd>
            </div>
            <div>
              <dt class="text-[13px] text-muted-foreground">Sent</dt>
              <dd class="mt-0.5 tabular-nums">{bytes(m.tx_bytes)}</dd>
            </div>
          </dl>
          {#if manageNetwork}
            <label class="mt-4 flex items-start gap-2.5 text-sm">
              <input type="checkbox" class="mt-1" checked={m.intermittent} disabled={!!busy} onchange={(e) => setIntermittent(e.currentTarget.checked)} />
              <span>
                Intermittent
                <span class="block text-[13px] text-muted-foreground">For a machine that isn't always on: it shows as asleep while it's away, with no alert.</span>
              </span>
            </label>
          {:else if m.intermittent}
            <p class="mt-4 text-[13px] text-muted-foreground">Intermittent: asleep while it's away, with no alert.</p>
          {/if}
        </Section>
      {:else if on}
        <p class="text-sm text-muted-foreground">
          Docktrine reaches this node at its own address. Move it onto the network from <a href="#/nodes" class="text-link hover:underline">Nodes</a>, so its apps can use private services.
        </p>
      {/if}

      {#if node.server}
        {@const isolated = !!node.server.isolated}
        <Section class={m || on ? "border-t pt-6" : ""} title="Isolation" level={3}>
          <p class="text-sm" data-testid="isolation-text">
            <span class="font-medium {isolated ? 'text-success' : 'text-warning'}">{isolated ? "On." : "Off."}</span>
            {isolated
              ? "Apps here reach each other only by the links they declare."
              : "Apps here share a network, so each can reach every other. Check the traffic first: it lists what isolation would cut off, and the docktrine.yaml lines that keep it."}
          </p>
          {#if manageNode}
            <div class="mt-3.5 flex flex-wrap gap-2">
              <Button size="sm" variant="outline" disabled={!!busy} onclick={sample} data-testid="sample">
                <ScanSearch /> {busy === "sampling" ? `Watching for ${SECONDS} s…` : "Check the traffic"}
              </Button>
              <Button size="sm" variant={isolated ? "ghost" : "secondary"} disabled={!!busy} onclick={switchIsolation} data-testid="isolate">
                {busy === "switching" ? "Switching…" : isolated ? "Turn off" : "Turn on"}
              </Button>
            </div>
          {:else}
            <p class="mt-2 text-[13px] text-muted-foreground" data-testid="isolation-readonly">Changing it takes the right to manage this node.</p>
          {/if}
          {#if report}<div class="mt-4"><Report {report} onclose={() => (report = null)} /></div>{/if}
        </Section>
      {/if}

      {#if node.server}
        {@const closed = !!node.server.ports_closed}
        <Section class="border-t pt-6" title="The node's own ports" level={3}>
          <p class="text-sm" data-testid="ports-text">
            <span class="font-medium {closed ? 'text-success' : 'text-warning'}">{closed ? "Closed." : "Open."}</span>
            {closed
              ? "Containers here can't open what listens on the node itself, but for the ports their app declares."
              : "Every container here can open what listens on the node itself, such as an exporter. Check who connects first: it lists what closing them would cut off, and the docktrine.yaml lines that keep it."}
          </p>
          {#if manageNode}
            <div class="mt-3.5 flex flex-wrap gap-2">
              <Button size="sm" variant="outline" disabled={!!busy} onclick={samplePorts} data-testid="sample-ports">
                <ScanSearch /> {busy === "ports" ? `Watching for ${SECONDS} s…` : "Check who connects"}
              </Button>
              {#if hasAgent || closed}
                <Button size="sm" variant={closed ? "ghost" : "secondary"} disabled={!!busy} onclick={switchPorts} data-testid="close-ports">
                  {busy === "closing" ? "Switching…" : closed ? "Open them" : "Close them"}
                </Button>
              {/if}
            </div>
            {#if !hasAgent && !closed}<p class="mt-2 text-[13px] text-muted-foreground">Only a node on the WireGuard network can close them.</p>{/if}
          {:else}
            <p class="mt-2 text-[13px] text-muted-foreground">Changing it takes the right to manage this node.</p>
          {/if}
          {#if ports}<div class="mt-4"><PortsReport report={ports} onclose={() => (ports = null)} /></div>{/if}
        </Section>
      {/if}

      {#if m && (manageNetwork || m.rotation || m.rotation_error)}
        <Section class="border-t pt-6" title="Key" level={3}>
          {#if m.rotation}<p class="text-sm text-warning mb-2" data-testid="rotation">Rotation {m.rotation}{m.rotation === "pending" ? ": it runs after the next handshake" : ""}</p>{/if}
          {#if m.rotation_error}<p class="text-sm text-destructive mb-2 break-words" data-testid="rotation-error">Last rotation failed: {m.rotation_error}</p>{/if}
          <p class="text-sm text-muted-foreground">The node makes its own WireGuard key; Docktrine never sees it. A new one keeps its address and routes.</p>
          {#if manageNetwork}
            <Button class="mt-3.5" size="sm" variant="outline" disabled={!!busy || m.rotation === "switching"} onclick={rotate}>
              <KeyRound /> {busy === "rotating" ? "Rotating…" : "Rotate key"}
            </Button>
          {/if}
        </Section>
      {/if}

      {#if m && manageNetwork}
        <Section class="border-t pt-6" title="Leave the network" level={3}>
          <p class="text-sm text-muted-foreground">Docktrine goes back to reaching it at its old address, if SSH still answers there.</p>
          <Button class="mt-3.5 text-destructive" size="sm" variant="outline" disabled={!!busy} onclick={leave}>
            <LogOut /> {busy === "leaving" ? "Leaving…" : "Leave"}
          </Button>
        </Section>
      {/if}
    </div>
  {/if}
</Drawer>
