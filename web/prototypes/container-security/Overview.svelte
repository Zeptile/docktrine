<script lang="ts">
  // #/security: what needs someone, over every node and app; /nodes and
  // /apps are where each stands
  import Alert from "$lib/components/ui/Alert.svelte";
  import AppIcon from "$lib/components/ui/AppIcon.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Readout from "$lib/components/ui/Readout.svelte";
  import SearchBox from "$lib/components/ui/SearchBox.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Summary from "$lib/components/ui/Summary.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import Tabs from "$lib/components/ui/Tabs.svelte";
  import { timeAgo } from "$lib/format";
  import { ChevronRight, CircleCheck, Server } from "lucide-svelte";
  import Items from "./parts/Items.svelte";
  import { ENVS, MACHINES, envHref, machineHref, machineName, nameOf } from "./data";
  import { attention, count, envState, machineState, minimumState } from "./security";

  let { tab, view }: { tab: string; view: string } = $props();
  let active = $derived(tab === "nodes" || tab === "apps" ? tab : "");
  // Seen by someone who manages no node: only their apps
  let own = $derived(view === "viewer");

  let machines = $derived(view === "fine" ? MACHINES.filter((m) => m.name === "hel-1") : view === "empty" ? [] : view === "loading" ? MACHINES.slice(0, 2) : MACHINES);
  let envs = $derived(view === "fine" ? ENVS.filter((e) => e.app === "notes" || e.app === "runner") : view === "empty" ? [] : ENVS);
  let needs = $derived(attention(machines, envs));
  let inQuarantine = $derived(envs.filter((e) => e.quarantine).length);
  let anything = $derived(needs.now.length + needs.later.length + needs.unknown.length);

  let search = $state("");
  let profile = $state("");
  let shown = $derived(envs.filter((e) => (!profile || e.security.profile === profile) && `${nameOf(e)} ${e.nodes.map((n) => n.node).join(" ")}`.includes(search.toLowerCase())));
  const minimumOf = (node: string) => MACHINES.find((m) => m.name === node)!.minimum;
</script>

<PageHeader title="Security">
  What a container could reach if someone took it over: the checks of every node, the limits of every app, and what runs with more than it was given.
  <a href="#/docs/operations" class="text-link hover:underline whitespace-nowrap">How it works</a>
</PageHeader>

{#if view === "error"}
  <Alert>Couldn't load the nodes: the server didn't answer</Alert>
{:else if view === "empty"}
  <Empty title="No nodes yet" icon={Server}>Docktrine looks at each node that runs your apps, once an hour.</Empty>
{:else}
  {#if !own}
    <Summary class="mb-6" data-testid="summary">
      <Readout id="now" label="Act now" value={needs.now.length} href="#/security" tone={needs.now.some((i) => i.level === "bad") ? "text-destructive" : needs.now.length ? "text-warning" : ""} />
      <Readout id="later" label="To improve" value={needs.later.length} href="#/security" tone={needs.later.length ? "text-warning" : ""} />
      <Readout id="unknown" label="Not known" value={needs.unknown.length} href="#/security" />
      <Readout id="quarantine" label="In quarantine" value={inQuarantine} of="of {count(envs.length, 'app')}" href="#/security/apps" />
    </Summary>
    <Tabs label="Security" {active} tabs={[
      { id: "", label: "Needs attention", href: "#/security", count: needs.now.length + needs.later.length },
      { id: "nodes", label: "Nodes", href: "#/security/nodes", count: machines.length },
      { id: "apps", label: "Apps", href: "#/security/apps", count: envs.length },
    ]} />
  {/if}

  {#if active === "apps" || own}
    <div class="mb-4 flex flex-wrap items-center gap-2">
      <SearchBox bind:value={search} label="App or node" />
      <select class="input h-9 w-auto" aria-label="Profile" bind:value={profile}>
        <option value="">Every profile</option><option value="docker">docker</option><option value="default">default</option><option value="strict">strict</option>
      </select>
    </div>
    {#if shown.length}
      <Table data-testid="apps" columns={[{ id: "app", label: "App" }, { id: "profile", label: "Profile" }, { id: "minimum", label: "Minimum" }, { id: "state", label: "Now" }, { id: "open", label: "Open", quiet: true, card: "hide" }]}>
        {#each shown as e (nameOf(e))}
          {@const s = envState(e)}
          <tr class="group relative">
            <Cell col="app"><a href={envHref(nameOf(e))} class="inline-flex items-start gap-2 font-medium group-hover:text-link after:absolute after:inset-0"><AppIcon app={nameOf(e)} class="size-4 mt-0.5 text-brass" />{nameOf(e)}</a></Cell>
            <Cell col="profile">
              {e.security.profile}{#if e.security.sandbox === "gvisor"}, in gVisor{/if}
              {#if e.security.services}<span class="block text-[12px] text-muted-foreground">{Object.entries(e.security.services).map(([n, o]) => `${n}: ${o.profile || "its own settings"}`).join(", ")}</span>{/if}
            </Cell>
            <Cell col="minimum">
              {#each e.nodes as n (n.node)}{@const m = minimumState(n, minimumOf(n.node))}<span class="block"><State level={m.level} text="{n.node}: {m.text.toLowerCase()}" /></span>{/each}
            </Cell>
            <Cell col="state">{#if s}<State level={s.level} text={s.text} />{/if}</Cell>
            <Cell col="open" class="w-8"><ChevronRight class="size-4 text-muted-foreground group-hover:text-foreground" aria-hidden="true" /></Cell>
          </tr>
        {/each}
      </Table>
    {:else}<Empty>No app matches.</Empty>{/if}
  {:else if active === "nodes"}
    <Table data-testid="nodes" columns={[{ id: "node", label: "Node" }, { id: "checks", label: "Checks", card: "corner" }, { id: "ports", label: "Its own ports" }, { id: "minimum", label: "Minimum" }, { id: "runs", label: "Containers" }, { id: "open", label: "Open", quiet: true, card: "hide" }]}>
      {#each machines as m (m.name)}
        {@const s = machineState(m)}
        {@const looser = m.containers.filter((c) => c.status === "looser").length}
        {@const foreign = m.containers.filter((c) => c.status === "foreign" && !c.accepted).length}
        <tr class="group relative">
          <Cell col="node">
            <a href={machineHref(m)} class="font-medium group-hover:text-link after:absolute after:inset-0">{machineName(m)}</a>
            <span class="block text-[12px] text-muted-foreground">{m.name ? `Looked at ${timeAgo(m.at)}` : "Runs Docktrine, and is no node"}</span>
          </Cell>
          <Cell col="checks"><State {...s} /></Cell>
          <Cell col="ports">{#if m.name}<State level={m.error ? "off" : m.closed ? "ok" : "warn"} text={m.error ? "Not known" : m.closed ? "Closed" : "Open to containers"} />{/if}</Cell>
          <Cell col="minimum">{#if m.name}{m.minimum === "docker" ? "None" : m.minimum}{/if}</Cell>
          <Cell col="runs">
            {#if m.name && !m.error}{m.running} running
              {#if looser}<span class="block text-[12px] text-destructive">{looser} with more than deployed</span>{/if}
              {#if foreign}<span class="block text-[12px] text-warning">{foreign} of someone else's</span>{/if}
            {:else if m.name}<span class="text-muted-foreground">Not known</span>{/if}
          </Cell>
          <Cell col="open" class="w-8"><ChevronRight class="size-4 text-muted-foreground group-hover:text-foreground" aria-hidden="true" /></Cell>
        </tr>
      {/each}
    </Table>
    {#if view === "loading"}<div class="mt-4"><Loading label="Looking at 3 more" /></div>{/if}
  {:else}
    <div class="space-y-8" data-testid="attention">
      {#if view === "loading"}<Loading label="Looking at hel-1, mtl-1 and the gateway" />{/if}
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
      {#if !anything}
        <Empty title="Nothing needs attention" icon={CircleCheck}>Every check of {count(machines.length, "node")} is fine, and every container runs with what it was given. Docktrine keeps looking by itself.</Empty>
      {/if}
    </div>
  {/if}
{/if}
