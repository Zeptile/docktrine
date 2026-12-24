<script lang="ts">
  // Where it runs, how far each copy is behind, and moving the primary
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes } from "$lib/format";
  import { toast } from "$lib/toast";
  import { confirmAction } from "$lib/confirm";
  import { Copy, Plus } from "lucide-svelte";
  import { primary, replicas, type Db, type Instance } from "../data";
  import Checks from "$lib/components/ui/Checks.svelte";
  import DrawerButtons from "../parts/DrawerButtons.svelte";
  import State from "$lib/components/ui/State.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import TypeName from "$lib/components/ui/TypeName.svelte";

  let { db, base, item, may }: { db: Db; base: string; item?: string; may: boolean } = $props();
  let here = $derived(`${base}/replicas`);
  const close = () => (location.hash = here);
  let main = $derived(primary(db)!);
  let one = $derived(item?.startsWith("promote-") ? db.instances.find((i) => i.number === Number(item.slice(8))) : undefined);
  let lost = $derived(main.level === "bad");
  let readers = $derived(replicas(db).filter((r) => r.reads));
  let typed = $state("");
  $effect(() => { item; typed = ""; });
  const behind = (i: Instance) => (i.lagSeconds! < 1 ? "under a second" : i.lagSeconds! < 120 ? `${i.lagSeconds} seconds` : `${Math.round(i.lagSeconds! / 3600)} hours`);
  const promotable = (i: Instance) => i.role === "replica" && i.reads;

  async function remove(i: Instance) {
    if (await confirmAction({ title: `Remove the replica on ${i.node}?`, message: `Its copy of the data on ${i.node} is deleted. ${db.name} itself isn't touched.`, confirmLabel: "Remove", danger: true })) toast(`Removing the replica on ${i.node}`);
  }
</script>

<div class="space-y-8">
  <Section title="Where it runs">
    {#snippet actions()}{#if may}<Button size="sm" variant="outline" href={lost ? undefined : `${here}/add`} disabled={lost}><Plus /> Add a replica</Button>{/if}{/snippet}
    <Table columns={[{ id: "node", label: "Node" }, { id: "role", label: "Role", card: "corner" }, { id: "state", label: "State" }, { id: "lag", label: "Behind", align: "right" }, { id: "do", label: "Actions", quiet: true }]} data-testid="instances">
      {#each db.instances as i (i.number)}
        <tr>
          <Cell col="node" class="font-medium">{i.node}</Cell>
          <Cell col="role">{#if i.role === "primary"}<strong class="font-semibold">primary</strong>{:else}{i.state === "not confirmed stopped" ? "old primary" : "replica"}{/if}</Cell>
          <Cell col="state"><State level={i.level} text={i.state} note={i.note} /></Cell>
          <Cell col="lag" class="whitespace-nowrap">{#if i.lagSeconds !== undefined}<span class={i.lagSeconds > 60 ? "text-destructive" : ""}>{behind(i)}</span><span class="block text-[12px] text-muted-foreground">{bytes(i.lagBytes)}</span>{/if}</Cell>
          <Cell col="do">
            {#if may && i.role === "replica"}
              <div class="row-actions">
                {#if i.state === "can't catch up"}<Button size="sm" variant="ghost" onclick={() => toast(`Building the replica on ${i.node} again`)}>Build again</Button>{/if}
                {#if promotable(i)}<Button size="sm" variant={lost ? "outline" : "ghost"} href="{here}/promote-{i.number}">Promote</Button>{/if}
                {#if i.state !== "not confirmed stopped"}<Button size="sm" variant="ghost" class="hover:text-destructive" onclick={() => remove(i)}>Remove</Button>{/if}
              </div>
            {/if}
          </Cell>
        </tr>
      {/each}
    </Table>
    {#if db.instances.length === 1}
      <Empty title="No replicas" icon={Copy} class="mt-3">
        A replica on another node has every change within moments. Apps can read from it, and you can promote it if {main.node} is lost.
        {#snippet action()}{#if may}<Button href="{here}/add">Add a replica</Button>{/if}{/snippet}
      </Empty>
    {/if}
  </Section>

  <Section title="Names">
    {#snippet lead()}Apps keep the same names whichever node is the primary.{/snippet}
    <dl class="riveted px-4 sm:px-6 py-2 text-sm divide-y">
      <div class="py-2.5 grid sm:grid-cols-[16rem_minmax(0,1fr)] gap-x-6 gap-y-0.5"><dt class="font-mono text-[13px] break-all">{db.name}.internal</dt><dd class="text-muted-foreground">to read and write, goes to {main.node}{#if lost}, <span class="text-destructive">which doesn't answer</span>{/if}</dd></div>
      <div class="py-2.5 grid sm:grid-cols-[16rem_minmax(0,1fr)] gap-x-6 gap-y-0.5"><dt class="font-mono text-[13px] break-all">{db.name}-ro.internal</dt><dd class="text-muted-foreground">only to read, goes to {readers.length ? readers.map((r) => r.node).join(" and ") : `${main.node}, as no replica can be read from`}</dd></div>
    </dl>
  </Section>
</div>

<Drawer open={item === "add"} title="Add a replica" subtitle="Of {db.name}" onclose={close}>
  <div class="space-y-6">
    <div><label class="label" for="rnode">Node</label><select id="rnode" class="input"><option>par-1</option><option disabled>tor-1, has the primary</option></select><p class="hint">Another place than {main.node} is safer; a nearer one is less behind.</p></div>
    <Section title="Checks" level={3}>
      <Checks checks={[{ status: "ok", title: "par-1 is on the private network" }, { status: "ok", title: `Enough memory: ${db.memory}, as the primary has` }, { status: "ok", title: `Enough disk: ${bytes(db.size)} to copy, 240 GiB free` }, { status: "info", title: "Takes about 7 minutes", detail: `${db.name} keeps running, and is a little slower while it's copied.` }]} />
    </Section>
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} label="Add the replica" says="Copying {db.name} to par-1" />{/snippet}
</Drawer>

<Drawer open={!!one} title="Promote {one?.node ?? ''}" subtitle="To the primary of {db.name}" onclose={close}>
  {#if one && !lost}
    <div class="space-y-6">
      <p class="text-sm">{one.node} becomes the primary and {main.node} a replica. Nothing is lost: it only goes on when {one.node} has every change.</p>
      <Section title="Checks" level={3}>
        <Checks checks={[{ status: "ok", title: `${one.node} is ${behind(one)} behind` }, { status: "ok", title: "Both run the same version" }, { status: "ok", title: `Enough room on ${one.node} for its own snapshots` }]} />
      </Section>
      <Section title="What happens" level={3}>
        <Steps steps={[
          { text: `${main.node} stops, and is seen to be stopped`, note: "Apps can't connect from here on, for about 10 seconds." },
          { text: `${one.node} is checked to have the last change`, note: `If it doesn't, ${main.node} starts again and nothing has changed.` },
          { text: `${one.node} takes writes, and ${db.name}.internal goes there` },
          { text: `${main.node} comes back as a replica` },
          { text: `A full snapshot is taken on ${one.node}` },
        ]} />
      </Section>
    </div>
  {:else if one}
    <div class="space-y-6">
      <Alert><strong>{main.node} doesn't answer, so it can't be confirmed that it stopped.</strong> Only go on if you know it's down, or won't be back soon. This can't be undone.</Alert>
      <Section title="What can be lost" level={3}>
        <Checks checks={[
          { status: "warning", title: `Up to ${behind(one)} of changes, ${bytes(one.lagBytes)}`, detail: `How far ${one.node} was behind when it was last measured, 12 minutes ago, and still streaming.` },
          { status: "warning", title: `What ${main.node} still takes by itself`, detail: `If it's only cut off, apps on that same node can go on writing to it. That's events/production.` },
        ]} />
      </Section>
      <Section title="What happens" level={3}>
        <Steps steps={[
          { text: `${one.node} takes writes, and ${db.name}.internal goes there at once` },
          { text: `When ${main.node} answers again, it's stopped before anything else`, note: "Until then an alert stays open." },
          { text: "It's built again as a replica", note: "Its old data is kept for 7 days, so you can look for changes that didn't make it." },
        ]} />
      </Section>
      <TypeName name={db.name} bind:value={typed} />
    </div>
  {/if}
  {#snippet footer()}<DrawerButtons cancel={here} danger={lost} disabled={lost && typed !== db.name} label={lost ? `Promote ${one?.node} by force` : `Promote ${one?.node}`} says="Promoting {one?.node}" />{/snippet}
</Drawer>
