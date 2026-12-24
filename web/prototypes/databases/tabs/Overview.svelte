<script lang="ts">
  // How it is now, who uses it, and what was done to it
  import AppIcon from "$lib/components/ui/AppIcon.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes, timeAgo } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { Copy, Link as LinkIcon } from "lucide-svelte";
  import { latest, primary, replicas, type Db } from "../data";
  import Changes from "./Changes.svelte";
  import DrawerButtons from "../parts/DrawerButtons.svelte";
  import Fact from "$lib/components/ui/Fact.svelte";
  import Facts from "$lib/components/ui/Facts.svelte";
  import State from "$lib/components/ui/State.svelte";

  let { db, base, item, may }: { db: Db; base: string; item?: string; may: boolean } = $props();
  let link = $derived(item?.startsWith("link-") ? db.links[Number(item.slice(5))] : undefined);
  let lost = $derived(primary(db)?.level === "bad");
  let app = $state("notes/production");
  let ro = $state(false);
  const close = () => (location.hash = base);

  async function unlink() {
    const l = link!;
    if (await confirmAction({ title: `Unlink ${l.app}?`, message: `Its connections are cut now, its user is turned off and the secret ${l.secret} is removed. The data in ${l.database} stays until you drop it.`, confirmLabel: "Unlink", danger: true })) {
      close();
      toast(`${l.app} is unlinked`);
    }
  }
</script>

<div class="space-y-8">
  <Facts>
    <Fact label="Address">
      <p class="font-mono text-[13px] break-all">{db.name}.internal:5432
        <button class="align-middle p-1 -my-1 text-muted-foreground hover:text-foreground" aria-label="Copy the address" onclick={() => toast("Copied")}><Copy class="size-3.5" /></button></p>
      {#if replicas(db).length}<p class="font-mono text-[12px] text-muted-foreground break-all">{db.name}-ro.internal, to read</p>{/if}
    </Fact>
    <Fact label="State">
      <p class="font-semibold"><State level={lost ? "bad" : "ok"} text={lost ? db.state : "running"} /></p>
      <p class="text-[12px] text-muted-foreground">{db.connections === undefined ? "connections unknown" : `${db.connections} of ${db.maxConnections} connections`}</p>
    </Fact>
    <Fact label="Last snapshot">
      {#if latest(db)}
        <p>{timeAgo(latest(db)?.at)}</p>
        <p class="text-[12px] {db.targets.some((t) => t.level === 'bad') ? 'text-destructive' : 'text-muted-foreground'}">{db.targets.map((t) => (t.level === "bad" ? `${t.title}: ${t.state}` : t.title.toLowerCase() === "s3" ? "in S3" : "on the node")).join(", ")}</p>
      {:else}<p>none yet</p><p class="text-[12px] text-muted-foreground">the first is tonight at 03:00</p>{/if}
    </Fact>
    <Fact label="Size">
      <p>{bytes(db.size)}</p>
      <p class="text-[12px] {db.fullIn && db.fullIn < 30 ? 'text-warning' : 'text-muted-foreground'}">{bytes(db.diskFree)} free{#if db.fullIn && db.fullIn < 365}, full in {db.fullIn} days{/if}</p>
    </Fact>
  </Facts>

  <Section title="Linked apps">
    {#if !db.links.length}
      <Empty title="No app uses it yet" icon={LinkIcon}>
        Linking makes a database and a user for the app, lets it through the node firewall, and sets its connection string as a secret.
        {#snippet action()}{#if may}<Button href="{base}/overview/link">Link an app</Button><Button variant="outline" href="{base}/data/import">Import a database</Button>{/if}{/snippet}
      </Empty>
    {:else}
      <Table columns={[{ id: "app", label: "App" }, { id: "state", label: "State", card: "corner" }, { id: "db", label: "Its database" }, { id: "secret", label: "Secret" }, { id: "n", label: "Connections", align: "right" }, { id: "do", label: "Actions", quiet: true }]} data-testid="links">
        {#each db.links as l, i (l.app)}
          <tr class="group relative">
            <Cell col="app"><a href="{base}/overview/link-{i}" class="font-medium group-hover:text-link after:absolute after:inset-0"><AppIcon app={l.app} class="inline size-4 -mt-0.5 mr-2 text-muted-foreground" />{l.app}</a></Cell>
            <Cell col="state"><State level={l.level} text={l.state} /></Cell>
            <Cell col="db" class={l.level === "warn" && l.state === "to approve" ? "text-muted-foreground" : "font-mono"}>{l.database}</Cell>
            <Cell col="secret" class="font-mono break-all">{l.secret}{#if l.replicasSecret}<span class="block text-[12px] text-muted-foreground">{l.replicasSecret}</span>{/if}</Cell>
            <Cell col="n">{l.connections}</Cell>
            <Cell col="do">{#if may && l.state === "to approve"}<div class="row-actions relative z-10"><Button size="sm" variant="ghost" onclick={() => toast(`${l.app} isn't linked`)}>Refuse</Button><Button size="sm" variant="outline" onclick={() => toast(`${l.app} is linked`)}>Approve</Button></div>{/if}</Cell>
          </tr>
        {/each}
      </Table>
    {/if}
  </Section>

  <Changes {db} {base} {item} />
</div>

<Drawer open={item === "link"} title="Link an app" subtitle="To {db.name}" onclose={close}>
  <div class="space-y-5">
    <div>
      <label class="label" for="link-app">App and environment</label>
      <select id="link-app" class="input" bind:value={app}><option>notes/production</option><option>status-page/production</option><option>shop/staging</option></select>
    </div>
    <div>
      <label class="label" for="dbname">Its database</label>
      <input id="dbname" class="input font-mono" value={app.split("/")[0]} />
      <p class="hint">Made if it isn't there, with a user that owns it and can't see the others.</p>
    </div>
    <div>
      <label class="label" for="secret">Secret for the connection string</label>
      <input id="secret" class="input font-mono" value="DATABASE_URL" />
      <p class="hint">Docktrine sets it and changes it with the password. The app has it from its next deploy.</p>
    </div>
    <label class="flex items-start gap-2.5 text-sm {replicas(db).length ? '' : 'opacity-60'}">
      <input type="checkbox" class="mt-1" bind:checked={ro} disabled={!replicas(db).length} />
      <span>Also one for reading from replicas<span class="block text-[13px] text-muted-foreground">{replicas(db).length ? "What it reads there can be a moment old." : `${db.name} has no replicas.`}</span></span>
    </label>
    {#if ro}<div><label class="label" for="ro">Secret for reading</label><input id="ro" class="input font-mono" value="DATABASE_RO_URL" /></div>{/if}
    <p class="text-[13px] text-muted-foreground border-t pt-4">Or in the app's <code>docktrine.yaml</code>: <code>databases: [&#123; name: {db.name} &#125;]</code></p>
  </div>
  {#snippet footer()}<DrawerButtons cancel={base} label="Link {app}" says="{app} is linked to {db.name}. Deploy it to use the secret." />{/snippet}
</Drawer>

<Drawer open={!!link} title={link?.app ?? ""} subtitle="Linked to {db.name}" onclose={close}>
  {#if link}
    <div class="space-y-7">
      <Section title="Connection" level={3}>
        <p class="text-sm"><State level={link.level} text={link.state} note={link.note} /></p>
        <dl class="mt-4 grid grid-cols-2 gap-x-6 gap-y-3 text-sm">
          <div><dt class="text-[13px] text-muted-foreground">Its database</dt><dd class="mt-0.5 font-mono text-[13px]">{link.database}</dd></div>
          <div><dt class="text-[13px] text-muted-foreground">Connections</dt><dd class="mt-0.5 tabular-nums">{link.connections}</dd></div>
          <div class="min-w-0"><dt class="text-[13px] text-muted-foreground">Secrets</dt><dd class="mt-0.5 font-mono text-[13px] break-all">{link.secret}{#if link.replicasSecret}<br />{link.replicasSecret}{/if}</dd></div>
          <div><dt class="text-[13px] text-muted-foreground">App</dt><dd class="mt-0.5"><a class="text-link hover:underline" href="#/apps/{link.app}">Open {link.app}</a></dd></div>
        </dl>
      </Section>
      {#if may}
        <div class="space-y-3">
          <Setting title="Password">Changed {timeAgo(link.rotated)}. A new one goes into the secret and the app is deployed; the old one works until nothing uses it.
            {#snippet action()}<Button size="sm" variant="outline" onclick={() => { close(); toast(`A new password for ${link!.app}: deploying it`); }}>Rotate</Button>{/snippet}</Setting>
          <Setting title="Unlink">Cuts it off and removes the secret. The data stays.
            {#snippet action()}<Button size="sm" variant="outline" class="hover:text-destructive" onclick={unlink}>Unlink</Button>{/snippet}</Setting>
        </div>
      {/if}
    </div>
  {/if}
</Drawer>
