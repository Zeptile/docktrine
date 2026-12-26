<script lang="ts">
  // #/security/nodes/<node> and #/security/gateway: one machine's checks,
  // what its apps may do, and what runs there
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { lamp } from "$lib/components/ui/state";
  import { timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { RefreshCw } from "lucide-svelte";
  import { MACHINES, machineHref, machineName, type Runs } from "./data";
  import ContainerDrawer from "./drawers/Container.svelte";
  import MinimumDrawer from "./drawers/Minimum.svelte";
  import PortsDrawer from "./drawers/Ports.svelte";
  import Findings from "./parts/Findings.svelte";
  import { capital, count, list, machineLevel, machineState } from "./security";

  let { name, item = "", view }: { name: string; item?: string; view: string } = $props();
  let m = $derived(MACHINES.find((x) => x.name === name));
  let here = $derived(machineHref(name));
  let may = $derived(view !== "viewer");
  const close = () => (location.hash = here);

  let stands = $derived(m && machineState(m));
  let listed = $derived(m?.containers.filter((c) => c.status !== "unknown" && !c.accepted) ?? []);
  let accepted = $derived(m?.containers.filter((c) => c.accepted) ?? []);
  let before = $derived(m?.containers.filter((c) => c.status === "unknown") ?? []);
  let container = $derived(item.startsWith("container-") ? m?.containers.find((c) => c.name === item.slice(10)) : undefined);
  const said = (c: Runs) => capital(list(c.more.length ? c.more : c.reaches));
</script>

<PageHeader title={m ? machineName(m) : name} back={{ href: "#/security/nodes", label: "Security of nodes" }}>
  {#snippet light()}{#if stands}<span class="light {lamp[machineLevel(m!)]}"></span>{/if}{/snippet}
  {#snippet actions()}{#if m && view !== "loading"}<Button variant="outline" onclick={() => toast(`Looks at ${machineName(m!)} now, which takes a few seconds`)}><RefreshCw /> Look again</Button>{/if}{/snippet}
  {#if m}{m.name ? "What stands between its containers and the node." : "The machine Docktrine runs on. Whoever controls it controls every node, so it has checks of its own."}{/if}
</PageHeader>

{#if !m}
  <Empty title="No node is called {name}">It may have been removed.
    {#snippet action()}<Button variant="outline" href="#/security/nodes">Nodes</Button>{/snippet}
  </Empty>
{:else if view === "loading"}
  <Loading label="Looking at {machineName(m)}, which takes a few seconds" />
{:else}
  <div class="space-y-8">
    {#if m.error}<Alert kind="warning">{m.name} couldn't be asked, so nothing here is known now: {m.error}. Alerts it had stay open until it answers.</Alert>{/if}
    {#if m.name}
      <Facts>
        <Fact label="Checks"><p><State {...stands!} /></p><p class="text-[13px] text-muted-foreground">Looked at {timeAgo(m.at)}</p></Fact>
        <Fact label="Its own ports"><p><State level={m.error ? "off" : m.closed ? "ok" : "warn"} text={m.error ? "Not known" : m.closed ? "Closed to containers" : "Open to containers"} /></p></Fact>
        <Fact label="Minimum profile"><p>{m.minimum === "docker" ? "None" : m.minimum}</p></Fact>
        <Fact label="Containers"><p>{m.error ? "Not known" : `${m.running} running`}</p>{#if listed.length}<p class="text-[13px] {listed.some((c) => c.critical) ? 'text-destructive' : 'text-warning'}">{listed.length} to look at</p>{/if}</Fact>
      </Facts>
    {/if}

    <Section title="Checks" data-testid="checks">
      <Findings machine={m} {may} />
      <p class="hint">Known ways out of a container are from a list of 2026-12-25, updated with Docktrine.</p>
    </Section>

    {#if m.name}
      <Section title="What its apps may do" data-testid="settings">
        <div class="space-y-3">
          <Setting title="Minimum profile">
            {#snippet badge()}<span class="font-normal text-muted-foreground">{m!.minimum === "docker" ? "None" : m!.minimum}</span>{/snippet}
            {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/minimum">Change</Button>{/if}{/snippet}
            <p>{m.minimum === "docker" ? "Whoever deploys here may give a container all that Docker gives by default." : `A deploy that asks for more than ${m.minimum} needs the right to reach the node, is confirmed, and goes to the audit log.`}</p>
          </Setting>
          <Setting title="The node's own ports">
            {#snippet badge()}<span class="font-normal {m!.closed || m!.error ? 'text-muted-foreground' : 'text-warning'}">{m!.closed ? "Closed" : "Open"}</span>{/snippet}
            {#snippet action()}{#if may && !m!.error}<Button size="sm" variant="outline" href="{here}/ports">{m!.closed ? "Who connects" : "Close them"}</Button>{/if}{/snippet}
            <p>{m.closed ? "Containers can't open what listens on the node itself, but for the ports their app declares." : "Every container can open what listens on the node itself, such as an exporter or a database."}</p>
          </Setting>
          <Setting title="Apps among themselves">
            {#snippet badge()}<span class="font-normal {m!.isolated ? 'text-muted-foreground' : 'text-warning'}">{m!.isolated ? "Isolated" : "Open to each other"}</span>{/snippet}
            {#snippet action()}<Button size="sm" variant="outline" href="#/network/nodes/{encodeURIComponent(name)}">Network</Button>{/snippet}
            <p>{m.isolated ? "Apps reach each other only by the links they declare." : "Apps share a network, so each can reach every other."}</p>
          </Setting>
        </div>
      </Section>

      <Section title="Containers" data-testid="containers">
        {#snippet lead()}Those that run with more than Docktrine gave them, or that it didn't start and that reach the node.{/snippet}
        {#if m.error}<Empty>What runs there isn't known while {m.name} can't be asked.</Empty>
        {:else if listed.length}
          <Table columns={[{ id: "name", label: "Container" }, { id: "state", label: "What it is" }, { id: "what", label: "What it may do" }, { id: "actions", label: "Actions", quiet: true }]}>
            {#each listed as c (c.name)}
              <tr>
                <Cell col="name"><span class="font-medium font-mono [overflow-wrap:anywhere]">{c.name}</span><span class="block text-[12px] text-muted-foreground [overflow-wrap:anywhere]">{c.app ?? c.image}</span></Cell>
                <Cell col="state"><State level={c.critical ? "bad" : "warn"} text={c.status === "looser" ? "More than deployed" : "Someone else's"} /></Cell>
                <Cell col="what">{said(c)}</Cell>
                <Cell col="actions"><div class="row-actions"><Button size="sm" variant="outline" href="{here}/container-{encodeURIComponent(c.name)}">Look at it</Button></div></Cell>
              </tr>
            {/each}
          </Table>
        {:else}<Empty>None of {count(m.running, "container")}.</Empty>{/if}
        {#if before.length}
          <p class="hint">{capital(count(before.length, "container"))} of {list([...new Set(before.map((c) => c.app!))])} can't be compared yet: what a stack was given is recorded from its next deploy on.</p>
        {/if}
        {#each accepted as c (c.name)}
          <p class="hint">Accepted: <a class="text-link hover:underline font-mono" href="{here}/container-{encodeURIComponent(c.name)}">{c.name}</a>, by {c.accepted!.by} {timeAgo(c.accepted!.at)}: {c.accepted!.reason}</p>
        {/each}
      </Section>
    {/if}
  </div>

  {#if m.name}
    <MinimumDrawer machine={m} open={item === "minimum" && may} {close} />
    <PortsDrawer machine={m} open={item === "ports" && may} {close} />
    <ContainerDrawer {container} node={m.name} {may} {close} />
  {/if}
{/if}
