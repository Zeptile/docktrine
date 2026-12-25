<script lang="ts">
  import { onMount } from "svelte";
  import { api, ApiError, type DatabaseDetails, type ManagedDatabase } from "$lib/api";
  import { byUrgency, consumer, copied, linked, names, primary, replicas, statusOf, summary, usable, version } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { can } from "$lib/session";
  import { Database, Plus } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Loading from "../ui/Loading.svelte";
  import PageHeader from "../ui/PageHeader.svelte";
  import Readout from "../ui/Readout.svelte";
  import State from "../ui/State.svelte";
  import Summary from "../ui/Summary.svelte";
  import Table from "../ui/Table.svelte";

  // Names at once, and how each is when the nodes have answered
  let all = $state<(ManagedDatabase & Partial<DatabaseDetails>)[] | null>(null);
  let asked = $state(false);
  let error = $state<string | null>(null);
  let may = $derived($can("databases.manage"));

  async function load() {
    try {
      all = await api.databases.details();
      asked = true;
      error = null;
    } catch (e) {
      error = e instanceof ApiError ? e.message : "the server didn't answer";
    }
  }

  onMount(() => {
    let left = false;
    let timer: ReturnType<typeof setTimeout>;
    api.databases.list().then((list) => (all ??= list), () => {});
    // One after the other: a node that doesn't answer takes 10 seconds
    const poll = async () => {
      if (!document.hidden) await load();
      if (!left) timer = setTimeout(poll, all?.some((d) => summary(d).running) ? 2000 : 15_000);
    };
    poll();
    return () => { left = true; clearTimeout(timer); };
  });

  let rows = $derived((all ?? []).map((d) => ({ d, s: summary(d), now: statusOf(d)?.health, links: d.links ? linked(d as DatabaseDetails) : [] })).sort(byUrgency));
  let attention = $derived(rows.filter((r) => r.s.level === "bad" || r.s.level === "warn"));
  let live = $derived(rows.filter((r) => usable(r.d)));
  const sum = (of: (r: (typeof rows)[number]) => number) => rows.reduce((n, r) => n + of(r), 0);
</script>

<PageHeader title="Databases">
  PostgreSQL on your nodes, on the private network only. Each linked app has a database and user of its own, and snapshots are taken while it runs.
  {#snippet actions()}{#if may && all?.length}<Button href="#/databases/new"><Plus /> Create a database</Button>{/if}{/snippet}
</PageHeader>

{#if error}<Alert class="mb-6">Couldn't load the databases: {error}</Alert>{/if}
{#if !all}
  {#if !error}<Loading />{/if}
{:else if !all.length}
  <Empty title="No databases yet" icon={Database}>
    {may ? "Create one, link an app, and the app gets its connection string as a secret." : "Someone who may manage databases can create one."}
    {#snippet action()}{#if may}<Button href="#/databases/new"><Plus /> Create a database</Button>{/if}{/snippet}
  </Empty>
{:else}
  <Summary class="mb-6" data-testid="summary">
    <Readout id="attention" label="Need attention" value={asked ? attention.length : "…"} of="of {rows.length}" tone={attention.some((r) => r.s.level === "bad") ? "text-destructive" : attention.length ? "text-warning" : ""} />
    <Readout id="data" label="Data" value={asked ? bytes(sum((r) => r.now?.size_bytes ?? 0)) : "…"} />
    <Readout id="linked" label="Linked apps" value={asked ? sum((r) => r.links.length) : "…"} />
    <Readout id="copied" label="With a second copy" value={asked ? live.filter((r) => copied(r.d)).length : "…"} of="of {live.length}" />
  </Summary>
  <Table
    data-testid="databases"
    columns={[
      { id: "name", label: "Database" },
      { id: "state", label: "State", card: "corner" },
      { id: "where", label: "Runs on" },
      { id: "links", label: "Linked apps" },
      { id: "snapshot", label: "Last snapshot" },
      { id: "connections", label: "Connections", align: "right", wide: true },
      { id: "size", label: "Size", align: "right" },
    ]}
  >
    {#each rows as { d, s, now, links } (d.name)}
      <tr class="group relative">
        <Cell col="name">
          <a href="#/databases/{d.name}" class="font-medium group-hover:text-link after:absolute after:inset-0">{d.name}</a>
          <span class="block text-[12px] text-muted-foreground">PostgreSQL {version(d)}{#if d.upgrade && usable(d)}, {d.upgrade.version} is out{/if}</span>
        </Cell>
        <Cell col="state" class="whitespace-nowrap"><State level={s.level} text={s.text} /></Cell>
        <Cell col="where">{primary(d)?.server ?? ""}{#if replicas(d).length}<span class="block text-[12px] text-muted-foreground">replica{replicas(d).length > 1 ? "s" : ""} on {names(replicas(d).map((r) => r.server))}</span>{/if}</Cell>
        <Cell col="links">{#if links.length}{consumer(links[0])}{#if links.length > 1}<span class="block text-[12px] text-muted-foreground">and {links.length - 1} more</span>{/if}{/if}</Cell>
        <Cell col="snapshot" class="whitespace-nowrap {d.snapshots && usable(d) && (d.snapshots.failed || d.snapshots.overdue) ? 'text-warning' : 'text-muted-foreground'}">
          {#if d.snapshots?.last}{timeAgo(d.snapshots.last.started_at)}{:else if d.snapshots && usable(d)}none yet{/if}
        </Cell>
        <Cell col="connections">{now?.connections ?? ""}</Cell>
        <Cell col="size" class="whitespace-nowrap">{now ? bytes(now.size_bytes) : ""}</Cell>
      </tr>
    {/each}
  </Table>
{/if}
