<script lang="ts">
  // One node, or the gateway: its checks, what its apps may do, and what
  // runs there. Its drawers have an address each
  import type { RunningContainer } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { appOf, capital, checkAction, containerHref, count, critical, errorOf, list, machineHref, machineLevel, machineName, machineState, portsState, runsError, runsOf, toLookAt, type Machine } from "$lib/security";
  import { RefreshCw } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Fact from "../ui/Fact.svelte";
  import Facts from "../ui/Facts.svelte";
  import Findings from "../ui/Findings.svelte";
  import Loading from "../ui/Loading.svelte";
  import PageHeader from "../ui/PageHeader.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import State from "../ui/State.svelte";
  import Table from "../ui/Table.svelte";
  import { lamp } from "../ui/state";
  import ContainerDrawer from "./ContainerDrawer.svelte";
  import MinimumDrawer from "./MinimumDrawer.svelte";
  import PortsDrawer from "./PortsDrawer.svelte";

  interface Props {
    name: string;
    // The open drawer: minimum, ports or container-<name>
    item: string;
    m?: Machine;
    listed: boolean;
    error: string;
    mayLook: boolean;
    onlook: () => void;
    onretry: () => void;
    onchange: () => Promise<void>;
    // Only what runs there changed
    oncontainers: () => Promise<void>;
  }
  let { name, item, m, listed, error, mayLook, onlook, onretry, onchange, oncontainers }: Props = $props();
  let here = $derived(machineHref(name));
  const close = () => (location.hash = here);

  let looking = $derived(!!m && !m.checks && !m.checksError);
  let failed = $derived(m && errorOf(m));
  let stands = $derived(m && machineState(m));
  let ports = $derived(m && portsState(m));
  let minimum = $derived(m?.server?.minimum_profile ?? "docker");
  let closed = $derived(!!m?.server?.ports_closed);
  let isolated = $derived(!!m?.server?.isolated);

  let noRuns = $derived(m && runsError(m));
  let listedRuns = $derived(m ? toLookAt(m) : []);
  let accepted = $derived(m ? runsOf(m).filter((c) => c.accepted) : []);
  let before = $derived(m ? runsOf(m).filter((c) => c.status === "unknown") : []);
  let wanted = $derived(item.startsWith("container-") ? item.slice(10) : "");
  let container = $derived(wanted && m ? runsOf(m).find((c) => c.name === wanted) : undefined);
  const said = (c: RunningContainer) => capital(list(c.more.length ? c.more : c.reaches));
</script>

<PageHeader title={machineName(name)} back={{ href: "#/security/nodes", label: "Security of nodes" }}>
  {#snippet light()}{#if m}<span class="light {lamp[machineLevel(m)]}"></span>{/if}{/snippet}
  {#snippet actions()}{#if m}<Button variant="outline" disabled={looking} onclick={onlook}><RefreshCw /> Look again</Button>{/if}{/snippet}
  {#if m}{name ? "What stands between its containers and the node." : "The machine Docktrine runs on. Whoever controls it controls every node, so it has checks of its own."}{/if}
</PageHeader>

{#if error && !m}
  <Alert>{error}</Alert>
  <Button variant="outline" class="mt-4" onclick={onretry}>Try again</Button>
{:else if !mayLook}
  <Alert kind="warning">{name ? `Looking at ${name} takes the right to manage it.` : "Looking at the gateway takes the right to manage every node."}</Alert>
{:else if !listed}
  <Loading label="Loading {name || 'the gateway'}" />
{:else if !m}
  <Empty title={name ? `No node is called ${name}` : "The gateway is one of the nodes"}>{name ? "It may have been removed." : "Its own checks are with that node's."}
    {#snippet action()}<Button variant="outline" href="#/security/nodes">Nodes</Button>{/snippet}
  </Empty>
{:else if looking}
  <Loading label="Looking at {name || 'the gateway'}, which takes a few seconds" />
{:else}
  <div class="space-y-8">
    {#if failed}<Alert kind="warning">{machineName(name)} couldn't be asked, so its checks aren't known now: {failed.replace(/\.$/, "")}. Alerts it had stay open until it answers.</Alert>{/if}
    {#if name}
      <Facts>
        <Fact label="Checks"><p><State {...stands!} /></p>{#if m.checks}<p class="text-[13px] text-muted-foreground">Looked at {timeAgo(m.checks.at)}</p>{/if}</Fact>
        <Fact label="Its own ports"><p><State {...ports!} text={ports!.level === "ok" ? "Closed to containers" : ports!.text} /></p></Fact>
        <Fact label="Minimum profile"><p>{minimum === "docker" ? "None" : minimum}</p></Fact>
        <Fact label="Containers">
          <p>{noRuns ? "Not known" : m.containers ? `${m.containers.running} running` : "Looking…"}</p>
          {#if listedRuns.length}<p class="text-[13px] {listedRuns.some(critical) ? 'text-destructive' : 'text-warning'}">{listedRuns.length} to look at</p>{/if}
        </Fact>
      </Facts>
    {/if}

    {#if m.checks?.checks.length}
      <Section title="Checks" data-testid="checks">
        <Findings checks={m.checks.checks} action={(c) => checkAction(m!, c)} />
        {#if m.checks.versions_date}<p class="hint">Known ways out of a container are from a list of {m.checks.versions_date}, updated with Docktrine.</p>{/if}
      </Section>
    {/if}

    {#if name}
      <Section title="What its apps may do" data-testid="settings">
        <div class="space-y-3">
          <Setting title="Minimum profile">
            {#snippet badge()}<span class="font-normal text-muted-foreground">{minimum === "docker" ? "None" : minimum}</span>{/snippet}
            {#snippet action()}<Button size="sm" variant="outline" href="{here}/minimum">Change</Button>{/snippet}
            <p>{minimum === "docker" ? "Whoever deploys here may give a container all that Docker gives by default." : `A deploy that asks for more than ${minimum} needs the right to reach the node, is confirmed, and goes to the audit log.`}</p>
          </Setting>
          <Setting title="The node's own ports">
            {#snippet badge()}<span class="font-normal {closed ? 'text-muted-foreground' : 'text-warning'}">{closed ? "Closed" : "Open"}</span>{/snippet}
            {#snippet action()}<Button size="sm" variant="outline" href="{here}/ports">{closed ? "Who connects" : "Close them"}</Button>{/snippet}
            <p>{closed ? "Containers can't open what listens on the node itself, but for the ports their app declares." : "Every container can open what listens on the node itself, such as an exporter or a database."}</p>
          </Setting>
          <Setting title="Apps among themselves">
            {#snippet badge()}<span class="font-normal {isolated ? 'text-muted-foreground' : 'text-warning'}">{isolated ? "Isolated" : "Open to each other"}</span>{/snippet}
            {#snippet action()}<Button size="sm" variant="outline" href="#/network/nodes/{encodeURIComponent(name)}">Network</Button>{/snippet}
            <p>{isolated ? "Apps reach each other only by the links they declare." : "Apps share a network, so each can reach every other."}</p>
          </Setting>
        </div>
      </Section>

      <Section title="Containers" data-testid="containers">
        {#snippet lead()}Those that run with more than Docktrine gave them, or that it didn't start and that reach the node.{/snippet}
        {#if noRuns}<Alert kind="warning">What runs there isn't known: {noRuns}</Alert>
        {:else if !m.containers}<Loading label="Looking at what runs there" />
        {:else if listedRuns.length}
          <Table columns={[{ id: "name", label: "Container" }, { id: "state", label: "What it is" }, { id: "what", label: "What it may do" }, { id: "actions", label: "Actions", quiet: true }]}>
            {#each listedRuns as c (c.name)}
              <tr>
                <Cell col="name"><span class="font-medium font-mono [overflow-wrap:anywhere]">{c.name}</span><span class="block text-[12px] text-muted-foreground [overflow-wrap:anywhere]">{appOf(c) || c.image}</span></Cell>
                <Cell col="state"><State level={critical(c) ? "bad" : "warn"} text={c.status === "looser" ? "More than deployed" : "Someone else's"} /></Cell>
                <Cell col="what">{said(c)}</Cell>
                <Cell col="actions"><div class="row-actions"><Button size="sm" variant="outline" href={containerHref(name, c.name)}>Look at it</Button></div></Cell>
              </tr>
            {/each}
          </Table>
        {:else}<Empty>None of {count(m.containers.running, "container")}.</Empty>{/if}
        {#if before.length}
          <p class="hint">{count(before.length, "container")} of {list([...new Set(before.map((c) => appOf(c) || c.name))])} can't be compared yet: what an app was given is recorded from its next deploy on.</p>
        {/if}
        {#each accepted as c (c.name)}
          <p class="hint">Accepted: <a class="text-link hover:underline font-mono" href={containerHref(name, c.name)}>{c.name}</a>, by {c.accepted!.by} {timeAgo(c.accepted!.at)}: {c.accepted!.reason}</p>
        {/each}
      </Section>
    {/if}
  </div>

{/if}
{#if name && m?.server && mayLook}
  <MinimumDrawer node={name} {minimum} open={item === "minimum"} {close} {onchange} />
  <PortsDrawer node={name} {closed} local={m.server.host.startsWith("unix://")} open={item === "ports"} {close} {onchange} />
  <ContainerDrawer {container} node={name} gone={!!wanted && !!m.containers && !container ? wanted : ""} {close} onchange={oncontainers} />
{/if}
