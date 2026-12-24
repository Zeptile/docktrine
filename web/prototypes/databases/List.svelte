<script lang="ts">
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Readout from "$lib/components/ui/Readout.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes, timeAgo } from "$lib/format";
  import { Database, Plus } from "lucide-svelte";
  import { DATABASES, latest, primary, replicas, usable } from "./data";
  import State from "$lib/components/ui/State.svelte";

  let { view }: { view: string } = $props();

  let all = $derived(view === "empty" ? [] : DATABASES);
  let live = $derived(all.filter(usable));
  let attention = $derived(all.filter((d) => d.problems.length && d.level !== "off"));
  let failed = $derived(attention.filter((d) => d.level === "bad"));
  // What's wrong comes first, then by name
  const order = { bad: 0, warn: 1, busy: 2, ok: 3, off: 4 };
  let rows = $derived([...all].sort((a, b) => order[a.level] - order[b.level] || a.name.localeCompare(b.name)));
</script>

<PageHeader title="Databases">
  PostgreSQL on your nodes, on the private network only. Snapshots are taken while it runs, and replicas can be on other nodes.
  {#snippet actions()}{#if view !== "empty" && view !== "error"}<Button href="#/databases/new"><Plus /> Create a database</Button>{/if}{/snippet}
</PageHeader>

{#if view === "loading"}
  <Loading />
{:else if view === "error"}
  <Alert>Couldn't load the databases: the server didn't answer.</Alert>
{:else if !all.length}
  <Empty title="No databases yet" icon={Database}>
    Create one, link an app, and the app gets its connection string as a secret. You can also import one that runs inside an app now.
    {#snippet action()}<Button href="#/databases/new"><Plus /> Create a database</Button>{/snippet}
  </Empty>
{:else}
  <div class="riveted px-3 sm:px-4 py-2 grid grid-cols-2 sm:grid-cols-4 sm:divide-x mb-6" data-testid="summary">
    <Readout id="attention" label="Need attention" value={attention.length} of="of {all.length}" tone={failed.length ? "text-destructive" : attention.length ? "text-warning" : ""} />
    <Readout id="data" label="Data" value={bytes(all.reduce((n, d) => n + d.size, 0))} />
    <Readout id="linked" label="Linked apps" value={live.reduce((n, d) => n + d.links.length, 0)} />
    <Readout id="copied" label="With a second copy" value={live.filter((d) => replicas(d).length || d.targets.some((t) => t.id === "s3")).length} of="of {live.length}" />
  </div>
  <Table
    data-testid="databases"
    columns={[
      { id: "name", label: "Database" },
      { id: "state", label: "State", card: "corner" },
      { id: "where", label: "Runs on" },
      { id: "links", label: "Linked apps", wide: true },
      { id: "snapshot", label: "Last snapshot" },
      { id: "connections", label: "Connections", align: "right", wide: true },
      { id: "size", label: "Size", align: "right" },
    ]}
  >
    {#each rows as d (d.name)}
      <tr class="group relative">
        <Cell col="name">
          <a href="#/databases/{d.name}" class="font-medium group-hover:text-link after:absolute after:inset-0">{d.name}</a>
          <span class="block text-[12px] text-muted-foreground">PostgreSQL {d.version}{#if d.upgrade}, {d.upgrade} is out{/if}</span>
        </Cell>
        <Cell col="state" class="whitespace-nowrap"><State level={d.level} text={d.state} /></Cell>
        <Cell col="where">
          {#if primary(d)}{primary(d)?.node}{#if replicas(d).length}<span class="block text-[12px] text-muted-foreground">replica on {replicas(d).map((r) => r.node).join(", ")}</span>{/if}{/if}
        </Cell>
        <Cell col="links">{d.links.length ? d.links[0].app : ""}{#if d.links.length > 1}<span class="block text-[12px] text-muted-foreground">and {d.links.length - 1} more</span>{/if}</Cell>
        <Cell col="snapshot" class={d.targets.some((t) => t.level === "bad") ? "text-warning" : "text-muted-foreground"}>
          {#if latest(d)}{timeAgo(latest(d)?.at)}{:else if d.targets.length}none yet{/if}
        </Cell>
        <Cell col="connections">{d.connections ?? ""}</Cell>
        <Cell col="size" class="whitespace-nowrap">{d.size ? bytes(d.size) : ""}</Cell>
      </tr>
    {/each}
  </Table>
{/if}
