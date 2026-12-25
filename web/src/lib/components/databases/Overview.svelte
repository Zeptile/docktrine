<script lang="ts">
  // How it is now, who uses it, and what was done to it
  import type { DatabaseChange, DatabaseDetails, DatabaseLink, SnapshotTarget } from "$lib/api";
  import { api } from "$lib/api";
  import { consumer, fullIn, linkState, moment, primary, statusOf, summary, targetState } from "$lib/databases";
  import { copy } from "$lib/copy";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Copy, Link as LinkIcon } from "lucide-svelte";
  import AppIcon from "../ui/AppIcon.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Fact from "../ui/Fact.svelte";
  import Facts from "../ui/Facts.svelte";
  import Section from "../ui/Section.svelte";
  import State from "../ui/State.svelte";
  import Table from "../ui/Table.svelte";
  import Changes from "./Changes.svelte";
  import LinkForm from "./LinkForm.svelte";
  import LinkView from "./LinkView.svelte";

  interface Props {
    db: DatabaseDetails;
    base: string;
    item?: string;
    may: boolean;
    busy: boolean;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, base, item, may, busy, change }: Props = $props();

  let s = $derived(summary(db));
  let now = $derived(statusOf(db)?.health);
  let place = $derived(db.snapshots.targets.find((t) => t.kind === "node"));
  let away = $derived(db.snapshots.targets.find((t) => t.kind === "s3" && t.from));
  // Where they are, and what's wrong there
  const kept = (where: string, t: SnapshotTarget | undefined) => (!t || ["ok", "setup"].includes(t.state) ? where : `${where} (${targetState(t).text})`);
  let trouble = $derived([place, away].some((t) => t && targetState(t).level === "bad"));
  let full = $derived(fullIn(db.monitoring));
  let address = $derived(`${db.name}.internal:5432`);
  let link = $derived(item?.startsWith("link/") ? db.links.find((l) => `link/${consumer(l)}` === item) : undefined);
  const connections = (l: DatabaseLink) => (l.state === "linked" && l.dbname && now ? (now.apps?.[l.dbname] ?? 0) : "");
  const close = () => (location.hash = base);

  async function approve(l: DatabaseLink) {
    if (await change(() => api.databases.link(db.name, { app: l.app, environment: l.environment })) && l.environment === "preview") toast(`Previews of ${l.app} are approved`);
  }
  async function refuse(l: DatabaseLink) {
    if (await change(() => api.databases.unlink(db.name, l.app, l.environment))) toast(`${consumer(l)} isn't linked`);
  }
</script>

<div class="space-y-8">
  <Facts>
    <Fact label="Address">
      {#if db.hostname}
        <p class="font-mono text-[13px] break-all">{address}
          <button class="align-middle p-1 -my-1 text-muted-foreground hover:text-foreground" aria-label="Copy the address" onclick={() => copy(address, "the address")}><Copy class="size-3.5" /></button></p>
        {#if db.replicas_hostname}<p class="font-mono text-[12px] text-muted-foreground break-all">{db.replicas_hostname}, to read</p>
        {:else}<p class="text-[12px] text-muted-foreground">for linked apps</p>{/if}
      {:else}
        <p>none yet</p>
        <p class="text-[12px] text-muted-foreground">it gets one on the <a href="#/network" class="text-link hover:underline">private network</a>, with its first link</p>
      {/if}
    </Fact>
    <Fact label="State">
      <p class="font-semibold"><State level={s.level === "warn" ? "ok" : s.level} text={s.level === "warn" ? "running" : s.text} /></p>
      <p class="text-[12px] text-muted-foreground">{now ? `${now.connections} of ${now.max_connections} connections` : db.state === "stopped" ? "no connections" : "connections unknown"}</p>
    </Fact>
    <Fact label="Last snapshot">
      {#if db.snapshots.last}
        <p>{timeAgo(db.snapshots.last.started_at)}</p>
        <p class="text-[12px] {trouble ? 'text-destructive' : 'text-muted-foreground'}">{kept("on the node", place)}{#if away}{" "}{kept("and in S3", away)}{/if}</p>
      {:else}
        <p>none yet</p>
        {#if place}<p class="text-[12px] {trouble ? 'text-destructive' : 'text-muted-foreground'}">{trouble ? targetState(place).text : `the first is due ${moment(place.next_at)}`}</p>{/if}
      {/if}
    </Fact>
    <Fact label="Size">
      <p>{now ? bytes(now.size_bytes) : "unknown"}</p>
      <p class="text-[12px] {!db.monitoring.disk_soon ? 'text-muted-foreground' : (full ?? 0) <= 3 ? 'text-destructive' : 'text-warning'}">
        {#if db.monitoring.measured_at}{bytes(db.monitoring.disk_free_bytes)} free{#if full !== undefined}, full {full <= 1 ? "within a day" : `in ${full} days`}{/if}{:else}on {primary(db)?.server}{/if}</p>
    </Fact>
  </Facts>

  <Section title="Linked apps">
    {#if !db.links.length}
      <Empty title="No app uses it yet" icon={LinkIcon}>
        Linking makes a database and a user for the app, lets it through the node firewall, and sets its connection string as a secret.
        {#snippet action()}{#if may}<Button href={busy || db.state !== "running" ? undefined : `${base}/overview/link`} disabled={busy || db.state !== "running"}>Link an app</Button>{/if}{/snippet}
      </Empty>
    {:else}
      <Table columns={[{ id: "app", label: "App" }, { id: "state", label: "State", card: "corner" }, { id: "db", label: "Its database" }, { id: "secret", label: "Secret" }, { id: "n", label: "Connections", align: "right" }, { id: "do", label: "Actions", quiet: true }]} data-testid="links">
        {#each db.links as l (consumer(l))}
          {@const state = linkState(l)}
          <tr class="group relative">
            <Cell col="app"><a href="{base}/overview/link/{l.app}/{l.environment}" class="font-medium group-hover:text-link after:absolute after:inset-0"><AppIcon app={consumer(l)} class="inline size-4 -mt-0.5 mr-2 text-muted-foreground" />{consumer(l)}</a></Cell>
            <Cell col="state"><State level={state.level} text={state.text} /></Cell>
            <Cell col="db" class={l.dbname ? "font-mono [overflow-wrap:anywhere]" : "text-muted-foreground"}>{l.dbname || (l.state === "approved" ? "one per preview" : "")}</Cell>
            <Cell col="secret" class="font-mono [overflow-wrap:anywhere]">{l.secret}{#if l.replicas_secret}<span class="block text-[12px] text-muted-foreground">{l.replicas_secret}</span>{/if}</Cell>
            <Cell col="n">{connections(l)}</Cell>
            <Cell col="do">{#if may && l.state === "pending"}<div class="row-actions relative z-10"><Button size="sm" variant="ghost" disabled={busy} onclick={() => refuse(l)}>Refuse</Button><Button size="sm" variant="outline" disabled={busy || db.state !== "running"} onclick={() => approve(l)}>Approve</Button></div>{/if}</Cell>
          </tr>
        {/each}
      </Table>
    {/if}
  </Section>

  <Changes {db} {base} {item} />
</div>

{#if may}<LinkForm {db} open={item === "link"} {busy} onclose={close} {change} />{/if}
<LinkView {db} {link} connections={link ? connections(link) : ""} {may} {busy} onclose={close} {change} />
