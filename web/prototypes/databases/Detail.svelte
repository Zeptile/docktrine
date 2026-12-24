<script lang="ts">
  // One database. Over the tabs: its name, what's wrong with it and what's
  // being done to it, so those are seen from every tab. In them: everything
  // else, each in one place.
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Tabs from "$lib/components/ui/Tabs.svelte";
  import { toast } from "$lib/toast";
  import { Archive, Link, Play } from "lucide-svelte";
  import { ago, find, lamp, primary, replicas, usable, type Running } from "./data";
  import Destroy from "./tabs/Destroy.svelte";
  import Changes from "./tabs/Changes.svelte";
  import Console from "./tabs/Console.svelte";
  import Data from "./tabs/Data.svelte";
  import Logs from "./tabs/Logs.svelte";
  import Monitoring from "./tabs/Monitoring.svelte";
  import Overview from "./tabs/Overview.svelte";
  import Progress from "./parts/Progress.svelte";
  import Replicas from "./tabs/Replicas.svelte";
  import Settings from "./tabs/Settings.svelte";
  import Snapshots from "./tabs/Snapshots.svelte";

  let { name, tab = "overview", item, view }: { name: string; tab?: string; item?: string; view: string } = $props();

  let db = $derived(find(name));
  let base = $derived(`#/databases/${name}`);
  let may = $derived(view !== "viewer");
  let running = $derived<Running | undefined>(
    view === "upgrading"
      ? { id: 65, title: "Upgrading to 18.8", phases: ["Snapshot", "Upgrade the replicas", "Stop the primary", "Start 18.8", "Check it"], at: 3, since: ago(1.4), note: "Apps can't connect for a few seconds. If 18.8 doesn't answer within 2 minutes, 18.7 comes back." }
      : db?.running
  );

  let tabs = $derived(
    !db ? [] : [
      { id: "overview", label: "Overview", href: base },
      { id: "data", label: "Data and users", href: `${base}/data` },
      { id: "snapshots", label: "Snapshots", href: `${base}/snapshots` },
      { id: "replicas", label: "Replicas", href: `${base}/replicas`, count: replicas(db).length },
      { id: "monitoring", label: "Monitoring", href: `${base}/monitoring` },
      { id: "settings", label: "Settings", href: `${base}/settings` },
      { id: "logs", label: "Logs", href: `${base}/logs` },
      ...(may ? [{ id: "console", label: "Console", href: `${base}/console` }] : []),
    ]
  );
  // Eight tabs are wider than a phone: bring the open one into view. This
  // belongs in the shared Tabs
  let bar = $state<HTMLElement>();
  $effect(() => {
    tab;
    const nav = bar?.querySelector("nav");
    const open = nav?.querySelector<HTMLElement>("[aria-current]");
    if (nav && open) nav.scrollLeft = open.offsetLeft - nav.offsetLeft - (nav.clientWidth - open.offsetWidth) / 2;
  });
  const go = (to: string) => (to === "new" ? "#/databases/new" : to === "start" ? base : `${base}/${to}`);
</script>

{#if view === "loading"}
  <PageHeader title={name} back={{ href: "#/databases", label: "Databases" }} />
  <Loading />
{:else if view === "error"}
  <PageHeader title={name} back={{ href: "#/databases", label: "Databases" }} />
  <Alert>Couldn't load {name}: the server didn't answer.</Alert>
{:else if !db}
  <PageHeader title={name} back={{ href: "#/databases", label: "Databases" }} />
  <Alert>There is no database {name}, or you can't see it.</Alert>
{:else}
  <PageHeader title={db.name} back={{ href: "#/databases", label: "Databases" }}>
    {#snippet light()}<span class="light {running ? lamp.busy : lamp[db.level]}" title={db.state}></span>{/snippet}
    PostgreSQL {db.version}{#if primary(db)}{" "}on {primary(db)?.node}{/if}{#if replicas(db).length}, with {replicas(db).length === 1 ? "a replica" : `${replicas(db).length} replicas`} on {replicas(db).map((r) => r.node).join(" and ")}{/if}.
    {#snippet actions()}
      {#if may && usable(db)}
        <Button variant="outline" disabled={!!running || primary(db)?.level === "bad"} onclick={() => toast(`Taking a snapshot of ${db.name}`)}><Archive /> Take a snapshot</Button>
        <Button href={running ? undefined : `${base}/overview/link`} disabled={!!running}><Link /> Link an app</Button>
      {/if}
    {/snippet}
  </PageHeader>

  {#if db.problems.length || running}
    <div class="space-y-3 mb-6">
      {#if running}<Progress {running} log="{base}/overview/op-{running.id}" />{/if}
      {#each db.problems as p (p.title)}
        <Alert kind={p.kind}>
          <div data-testid="problem">
            <strong>{p.title}</strong> {p.text}
            {#if may && p.actions}
              <div class="flex flex-wrap gap-2 mt-2.5">
                {#each p.actions as a (a.label)}
                  <Button size="sm" variant="outline" href={go(a.to)} onclick={() => a.to === "start" && toast(`Starting ${db.name}`)}>{#if a.to === "start"}<Play />{/if}{a.label}</Button>
                {/each}
              </div>
            {/if}
          </div>
        </Alert>
      {/each}
    </div>
  {/if}

  {#if !usable(db)}
    <!-- Nothing runs, so there is nothing to put in tabs -->
    <Changes {db} {base} {item} />
  {:else}
    <div bind:this={bar}><Tabs {tabs} active={tab} label={db.name} /></div>
    {#if tab === "overview"}<Overview {db} {base} {item} {may} />
    {:else if tab === "data"}<Data {db} {base} {item} {may} />
    {:else if tab === "snapshots"}<Snapshots {db} {base} {item} {may} />
    {:else if tab === "replicas"}<Replicas {db} {base} {item} {may} />
    {:else if tab === "monitoring"}<Monitoring {db} {base} {item} {may} />
    {:else if tab === "settings"}<Settings {db} {base} {item} {may} />
    {:else if tab === "logs"}<Logs {db} />
    {:else if tab === "console" && may}<Console {db} />
    {:else}<Empty>There is no such tab.</Empty>{/if}
  {/if}
  <Destroy {db} open={tab === "settings" && item === "destroy"} close={usable(db) ? `${base}/settings` : base} />
{/if}
