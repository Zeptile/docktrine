<script lang="ts">
  // What needs someone, over every node and app; /nodes and /apps are where
  // each stands
  import type { AlertRow } from "$lib/api";
  import { timeAgo } from "$lib/format";
  import { answered, attention, count, envHref, envState, list, machineHref, machineName, machineState, minimumState, nameOf, portsState, profileOf, runsError, runsOf, type EnvSecurity, type Machine } from "$lib/security";
  import { ChevronRight, CircleCheck, RefreshCw, Server } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import AppIcon from "../ui/AppIcon.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Items from "../ui/Items.svelte";
  import Loading from "../ui/Loading.svelte";
  import PageHeader from "../ui/PageHeader.svelte";
  import Readout from "../ui/Readout.svelte";
  import SearchBox from "../ui/SearchBox.svelte";
  import Section from "../ui/Section.svelte";
  import State from "../ui/State.svelte";
  import Summary from "../ui/Summary.svelte";
  import Table from "../ui/Table.svelte";
  import Tabs from "../ui/Tabs.svelte";

  interface Props {
    active: "" | "nodes" | "apps";
    // Seen by someone who manages no node: only their apps
    own: boolean;
    machines: Machine[];
    envs: EnvSecurity[];
    alerts: AlertRow[];
    listed: boolean;
    appsListed: boolean;
    // Environments still being read
    reading: number;
    error: string;
    onlook: () => void;
  }
  let { active, own, machines, envs, alerts, listed, appsListed, reading, error, onlook }: Props = $props();
  let failed = $derived(!!error);

  let waiting = $derived(machines.filter((m) => !answered(m)).map((m) => (m.name ? m.name : "the gateway")));
  let nodes = $derived(machines.filter((m) => m.name));
  // Nothing more is coming: only then is a zero a zero
  let settled = $derived(listed && appsListed && !waiting.length && !reading);
  let needs = $derived(attention(machines, envs));
  let inQuarantine = $derived(envs.filter((e) => e.inQuarantine).length);
  let anything = $derived(needs.now.length + needs.later.length + needs.unknown.length);
  const number = (n: number, sure: boolean) => (n || sure ? n : "–");

  let search = $state("");
  let profile = $state("");
  let shown = $derived(envs.filter((e) => {
    const p = profileOf(e);
    return (!profile || p?.profile === profile || Object.values(p?.services ?? {}).some((s) => s.profile === profile)) && `${nameOf(e)} ${e.nodes.join(" ")}`.toLowerCase().includes(search.trim().toLowerCase());
  }));
</script>

<PageHeader title="Security">
  {#snippet actions()}{#if listed && (machines.length || own)}<Button variant="outline" disabled={!settled && !failed} onclick={onlook}><RefreshCw /> Look again</Button>{/if}{/snippet}
  What a container could reach if someone took it over: the checks of every node, the limits of every app, and what runs with more than it was given.
  <a href="#/docs/operations/checking-a-nodes-security" class="text-link hover:underline whitespace-nowrap">How it works</a>
</PageHeader>

{#if error}
  <Alert>{error}</Alert>
  <Button variant="outline" class="mt-4 mb-6" onclick={onlook}>Try again</Button>
{/if}
{#if !listed}
  {#if !failed}<Loading label="Loading the nodes" />{/if}
{:else if !own && !nodes.length}
  <Empty title="No nodes yet" icon={Server}>Docktrine looks at each node that runs your apps, once an hour.
    {#snippet action()}{#if machines.length}<Button variant="outline" href={machineHref("")}>The gateway's checks</Button>{/if}{/snippet}
  </Empty>
{:else}
  {#if !own}
    <Summary class="mb-6" data-testid="summary">
      <Readout id="now" label="Act now" value={number(needs.now.length, settled)} href="#/security" tone={needs.now.some((i) => i.level === "bad") ? "text-destructive" : needs.now.length ? "text-warning" : ""} />
      <Readout id="later" label="To improve" value={number(needs.later.length, settled)} href="#/security" tone={needs.later.length ? "text-warning" : ""} />
      <Readout id="unknown" label="Not known" value={number(needs.unknown.length, settled)} href="#/security" />
      <Readout id="quarantine" label="In quarantine" value={number(inQuarantine, appsListed)} of={appsListed ? `of ${count(envs.length, "app")}` : undefined} href="#/security/apps" />
    </Summary>
    <Tabs label="Security" {active} tabs={[
      { id: "", label: "Needs attention", href: "#/security", count: needs.now.length + needs.later.length },
      { id: "nodes", label: "Nodes", href: "#/security/nodes", count: machines.length },
      { id: "apps", label: "Apps", href: "#/security/apps", count: envs.length },
    ]} />
  {/if}

  {#if active === "apps"}
    {#if !appsListed}{#if !failed}<Loading label="Loading the apps" />{/if}
    {:else if !envs.length}<Empty title="No apps run yet">Each app that runs is listed here, with what it may do.</Empty>
    {:else}
      <div class="mb-4 flex flex-wrap items-center gap-2">
        <SearchBox bind:value={search} label="App or node" />
        <select class="input h-9 w-auto" aria-label="Profile" bind:value={profile}>
          <option value="">Every profile</option><option value="docker">docker</option><option value="default">default</option><option value="strict">strict</option>
        </select>
      </div>
      {#if shown.length}
        <Table data-testid="apps" columns={[{ id: "app", label: "App" }, { id: "profile", label: "Profile" }, { id: "minimum", label: "Minimum" }, { id: "state", label: "Now" }, { id: "open", label: "Open", quiet: true, card: "hide" }]}>
          {#each shown as e (nameOf(e))}
            {@const s = envState(e, alerts, machines)}
            {@const p = profileOf(e)}
            <tr class="group relative">
              <Cell col="app"><a href={envHref(e.app, e.env)} class="flex w-fit items-start gap-2 font-medium [overflow-wrap:anywhere] group-hover:text-link after:absolute after:inset-0"><AppIcon app={nameOf(e)} class="size-4 shrink-0 mt-0.5 text-brass" />{nameOf(e)}</a></Cell>
              <Cell col="profile">
                {#if p}{p.profile}{#if p.sandbox === "gvisor"}, in gVisor{/if}
                  {#if p.services}<span class="block text-[12px] text-muted-foreground">{Object.entries(p.services).map(([n, o]) => `${n}: ${o.profile || "its own settings"}`).join(", ")}</span>{/if}
                {:else}<span class="text-muted-foreground">{e.view || e.error ? "Not known" : "…"}</span>{/if}
              </Cell>
              <Cell col="minimum">
                {#if e.view}{#each e.view.nodes as n (n.node)}{@const m = minimumState(n)}<span class="block"><State level={m.level} text="{n.node}: {m.text.toLowerCase()}" /></span>{/each}
                {:else}<span class="text-muted-foreground">{e.error ? "Not known" : "…"}</span>{/if}
              </Cell>
              <Cell col="state">{#if s}<State level={s.level} text={s.text} />{/if}</Cell>
              <Cell col="open" class="w-8"><ChevronRight class="size-4 text-muted-foreground group-hover:text-foreground" aria-hidden="true" /></Cell>
            </tr>
          {/each}
        </Table>
      {:else}<Empty>No app matches.</Empty>{/if}
    {/if}
  {:else if active === "nodes"}
    <Table data-testid="nodes" columns={[{ id: "node", label: "Node" }, { id: "checks", label: "Checks", card: "corner" }, { id: "ports", label: "Its own ports" }, { id: "minimum", label: "Minimum" }, { id: "runs", label: "Containers" }, { id: "open", label: "Open", quiet: true, card: "hide" }]}>
      {#each machines as m (m.name)}
        {@const s = machineState(m)}
        {@const looser = runsOf(m).filter((c) => c.status === "looser").length}
        {@const foreign = runsOf(m).filter((c) => c.status === "foreign" && !c.accepted).length}
        {@const minimum = m.server?.minimum_profile ?? "docker"}
        <tr class="group relative">
          <Cell col="node">
            <a href={machineHref(m.name)} class="font-medium group-hover:text-link after:absolute after:inset-0">{machineName(m.name)}</a>
            <span class="block text-[12px] text-muted-foreground">{!m.name ? "Runs Docktrine, and is no node" : m.checks ? `Looked at ${timeAgo(m.checks.at)}` : ""}</span>
          </Cell>
          <Cell col="checks"><State {...s} /></Cell>
          <Cell col="ports">{#if m.name}{#if m.checks || m.checksError}<State {...portsState(m)} />{:else}<span class="text-muted-foreground">…</span>{/if}{/if}</Cell>
          <Cell col="minimum">{#if m.name}{minimum === "docker" ? "None" : minimum}{/if}</Cell>
          <Cell col="runs">
            {#if m.containers && !runsError(m)}{m.containers.running} running
              {#if looser}<span class="block text-[12px] text-destructive">{looser} with more than deployed</span>{/if}
              {#if foreign}<span class="block text-[12px] text-warning">{foreign} of someone else's</span>{/if}
            {:else if m.name}<span class="text-muted-foreground">{runsError(m) ? "Not known" : "…"}</span>{/if}
          </Cell>
          <Cell col="open" class="w-8"><ChevronRight class="size-4 text-muted-foreground group-hover:text-foreground" aria-hidden="true" /></Cell>
        </tr>
      {/each}
    </Table>
  {:else}
    <div class="space-y-8" data-testid="attention">
      {#if !settled && !failed}<Loading label={waiting.length ? `Looking at ${waiting.length > 3 ? count(waiting.length, "machine") : list(waiting)}` : "Looking at the apps"} />{/if}
      {#if needs.now.length}<Section title="Act now"><Items items={needs.now} /></Section>{/if}
      {#if needs.later.length}
        <Section title="To improve"><Items items={needs.later} />
          {#snippet lead()}Layers that are missing or open. Nothing is wrong yet, and none of these raises an alert.{/snippet}
        </Section>
      {/if}
      {#if needs.unknown.length}
        <Section title="Not known"><Items items={needs.unknown} />
          {#snippet lead()}Docktrine couldn't tell, so it doesn't call these fine.{/snippet}
        </Section>
      {/if}
      {#if !anything && settled && !failed}
        <Empty title="Nothing needs attention" icon={CircleCheck}>Every check of {count(nodes.length, "node")} is fine, and every container runs with what it was given. Docktrine keeps looking by itself.</Empty>
      {/if}
    </div>
  {/if}
{/if}
