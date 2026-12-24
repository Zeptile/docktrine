<script lang="ts">
  // Its copies on other nodes, how far each is behind, the two names, and moving the primary
  import { api, ApiError, type Check, type DatabaseChange, type DatabaseDetails, type DatabaseInstance, type Server } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { behind, fenceState, names, primary, promotable, replicas, replicaState, statusOf } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { can } from "$lib/session";
  import { Copy, Plus } from "lucide-svelte";
  import Preflight from "../launch/Preflight.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Empty from "../ui/Empty.svelte";
  import Section from "../ui/Section.svelte";
  import State from "../ui/State.svelte";
  import Table from "../ui/Table.svelte";
  import Promote from "./Promote.svelte";

  interface Props {
    db: DatabaseDetails;
    base: string;
    item?: string;
    may: boolean;
    mayDestroy: boolean;
    busy: boolean;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, base, item, may, mayDestroy, busy, change }: Props = $props();

  let here = $derived(`${base}/replicas`);
  const close = () => (location.hash = here);
  let main = $derived(primary(db)?.server ?? "its node");
  let up = $derived(statusOf(db)?.healthy ?? true);
  const roles = ["primary", "replica", "fenced", "removed"];
  let rows = $derived(db.instances.filter((i) => roles.includes(i.role)).sort((a, b) => roles.indexOf(a.role) - roles.indexOf(b.role)));
  let readers = $derived(replicas(db).filter((r) => r.reads));
  let off = $derived(busy || db.state !== "running" || !up);

  function stateOf(i: DatabaseInstance) {
    if (i.role === "removed") return { level: "off" as const, text: "removed", note: `What it has on ${i.server} is deleted once ${i.server} answers` };
    if (i.role === "replica") return replicaState(db, i);
    if (i.role === "fenced") return fenceState(i);
    if (db.state === "stopped") return { level: "off" as const, text: "stopped", note: "" };
    return up ? { level: "ok" as const, text: "running", note: "" } : { level: "bad" as const, text: "doesn't answer", note: "" };
  }

  async function remove(i: DatabaseInstance) {
    if (await confirmAction({ title: `Remove the replica on ${i.server}?`, message: `Its copy of the data on ${i.server} is deleted. ${db.name} itself isn't touched.`, confirmLabel: "Remove", danger: true })) {
      await change(() => api.databases.removeReplica(db.name, i.number));
    }
  }
  async function rebuild(i: DatabaseInstance) {
    if (await confirmAction({ title: `Build the replica on ${i.server} again?`, message: `Its old copy is deleted, and the data is copied from ${main} again. ${db.name} keeps running, and is a little slower meanwhile.`, confirmLabel: "Build it again" })) {
      await change(() => api.databases.rebuildReplica(db.name, i.number));
    }
  }

  async function forget(i: DatabaseInstance) {
    if (await confirmAction({ title: `Delete the old primary's data on ${i.server}?`, message: `It may have writes that didn't make it to ${main}. This can't be undone. ${db.name} itself isn't touched.`, confirmLabel: "Delete it", danger: true })) {
      await change(() => api.databases.removeReplica(db.name, i.number));
    }
  }

  let promoting = $derived(item?.startsWith("promote-") ? replicas(db).find((r) => r.number === Number(item.slice(8))) : undefined);
  // Its node too, and also while it's stopped or lost: the drawer says what's in the way
  const mayPromote = (i: DatabaseInstance) => may && promotable(i) && $can("databases.manage", { database: db.name, server: i.server });

  // Adding one
  let open = $derived(may && item === "add");
  let nodes = $state<Server[] | null>(null);
  let error = $state<string | null>(null);
  let chosen = $state("");
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  let sending = $state(false);
  let refused = $state("");
  $effect(() => {
    if (!open) return;
    [chosen, refused, sending] = ["", "", false];
    api.servers.list().then((list) => { nodes = list; error = null; }, (e) => (error = e instanceof ApiError ? e.message : "the server didn't answer"));
  });
  const taken = (node: string) => {
    // Beside the data of an old primary there can be a new replica
    const i = db.instances.find((x) => x.server === node && !(x.role === "fenced" && x.fence !== "pending"));
    return !i ? "" : i.role === "fenced" ? "has an old primary" : i.role === "replica" ? "has a replica" : i.role === "removed" ? "still has a removed one" : "has the primary";
  };
  // With a grant on a node only that one; with one on this database, any
  let mine = $derived((nodes ?? []).filter((n) => $can("databases.manage", { database: db.name, server: n.name })));
  let node = $derived(chosen || mine.find((n) => !taken(n.name))?.name || "");
  let request = $derived(open && node ? { node } : null);
  let ready = $derived(!!request && !checking && !off && !sending && checks.length > 0 && !checks.some((c) => c.status === "failed"));

  async function add() {
    if (!ready) return;
    sending = true;
    refused = "";
    if (await change(() => api.databases.addReplica(db.name, node), (why) => (refused = why))) close();
    sending = false;
  }
</script>

<div class="space-y-8">
  <Section title="Where it runs">
    {#snippet actions()}{#if may && rows.length > 1}<Button size="sm" variant="outline" href={off ? undefined : `${here}/add`} disabled={off}><Plus /> Add a replica</Button>{/if}{/snippet}
    <Table columns={[{ id: "node", label: "Node" }, { id: "role", label: "Role", card: "corner" }, { id: "state", label: "State" }, { id: "lag", label: "Behind", align: "right" }, { id: "do", label: "Actions", quiet: true }]} data-testid="instances">
      {#each rows as i (i.number)}
        {@const s = stateOf(i)}
        <tr>
          <Cell col="node" class="font-medium">{i.server}</Cell>
          <Cell col="role">{#if i.role === "primary"}<strong class="font-semibold">primary</strong>{:else if i.role === "fenced"}old primary{:else}replica{/if}</Cell>
          <Cell col="state"><State level={s.level} text={s.text} note={s.note} /></Cell>
          <Cell col="lag" class="whitespace-nowrap">{#if i.role === "replica" && i.lag_at}
            <span class={(i.lag_seconds ?? 0) > 60 ? "text-destructive" : ""}>{behind(i.lag_seconds ?? 0)}</span>
            {#if i.lag_bytes || i.state !== "streaming"}<span class="block text-[12px] text-muted-foreground">{bytes(i.lag_bytes ?? 0)}{#if i.state !== "streaming"}, {timeAgo(i.lag_at)}{/if}</span>{/if}
          {/if}</Cell>
          <Cell col="do">
            {#if may && i.role === "replica"}
              <div class="row-actions">
                {#if i.state === "lost"}<Button size="sm" variant="outline" disabled={off} onclick={() => rebuild(i)}>Build again</Button>{/if}
                {#if mayPromote(i)}<Button size="sm" variant={up ? "ghost" : "outline"} href={busy ? undefined : `${here}/promote-${i.number}`} disabled={busy}>Promote</Button>{/if}
                <Button size="sm" variant="ghost" class="hover:text-destructive" disabled={busy} onclick={() => remove(i)}>Remove</Button>
              </div>
            {:else if mayDestroy && i.role === "fenced" && i.fence === "kept"}
              <div class="row-actions"><Button size="sm" variant="ghost" class="hover:text-destructive" disabled={busy} onclick={() => forget(i)}>Delete its data</Button></div>
            {/if}
          </Cell>
        </tr>
      {/each}
    </Table>
    {#if rows.length === 1}
      <Empty title="No replicas" icon={Copy} class="mt-3">
        A replica on another node has every change within moments. Apps can read from it, and you can promote it if {main} is lost.
        {#snippet action()}{#if may}<Button href={off ? undefined : `${here}/add`} disabled={off}>Add a replica</Button>{/if}{/snippet}
      </Empty>
    {/if}
  </Section>

  {#if db.hostname}
    <Section title="Names">
      {#snippet lead()}Apps keep the same names whichever node is the primary.{/snippet}
      <dl class="riveted px-4 sm:px-6 py-2 text-sm divide-y" data-testid="names">
        <div class="py-2.5 grid sm:grid-cols-[16rem_minmax(0,1fr)] gap-x-6 gap-y-0.5"><dt class="font-mono text-[13px] break-all">{db.hostname}</dt><dd class="text-muted-foreground">to read and write, goes to {main}{#if !up && db.state === "running"}, <span class="text-destructive">which doesn't answer</span>{/if}</dd></div>
        {#if db.replicas_hostname}
          <div class="py-2.5 grid sm:grid-cols-[16rem_minmax(0,1fr)] gap-x-6 gap-y-0.5"><dt class="font-mono text-[13px] break-all">{db.replicas_hostname}</dt><dd class="text-muted-foreground">only to read, goes to {readers.length ? names(readers.map((r) => r.server)) : `${main}, as no replica can be read from`}</dd></div>
        {/if}
      </dl>
    </Section>
  {/if}
</div>

<Drawer {open} title="Add a replica" subtitle="Of {db.name}" onclose={close}>
  <div class="space-y-6">
    {#if error}<Alert>Couldn't load the nodes: {error}</Alert>{/if}
    <div>
      <label class="label" for="replica-node">Node</label>
      <select id="replica-node" class="input" value={node} onchange={(e) => (chosen = e.currentTarget.value)} disabled={!node}>
        {#if !node}<option value="">{nodes ? "No other node that you may use" : "Loading…"}</option>{/if}
        {#each mine as n (n.name)}<option value={n.name} disabled={!!taken(n.name)}>{n.name}{taken(n.name) ? `, ${taken(n.name)}` : ""}</option>{/each}
      </select>
      <p class="hint">Another place than {main} is safer; a nearer one is less behind.</p>
    </div>
    <div data-testid="replica-checks"><Preflight {request} check={(r, signal) => api.databases.preflightReplica(db.name, r.node, signal)} bind:checks bind:checking /></div>
    {#if refused}<Alert>{refused}</Alert>{/if}
  </div>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" onclick={close}>Cancel</Button>
      <Button disabled={!ready} onclick={add}>{sending ? "Starting…" : "Add the replica"}</Button>
    </div>
  {/snippet}
</Drawer>

{#if promoting}<Promote {db} replica={promoting} {here} {mayDestroy} {busy} {change} />{/if}
