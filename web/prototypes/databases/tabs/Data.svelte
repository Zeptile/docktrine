<script lang="ts">
  // What's inside the server: its databases with their extensions, and who
  // may sign in
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes, timeAgo } from "$lib/format";
  import { toast } from "$lib/toast";
  import { Database, Download, Plus } from "lucide-svelte";
  import type { Db } from "../data";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import DrawerButtons from "../parts/DrawerButtons.svelte";

  let { db, base, item, may }: { db: Db; base: string; item?: string; may: boolean } = $props();
  let here = $derived(`${base}/data`);
  let one = $derived(item?.startsWith("database-") ? db.databases[Number(item.slice(9))] : undefined);
  let source = $state<"app" | "address">("app");
  let rights = $state<"read" | "write">("read");
  let person = $state("");
  const close = () => (location.hash = here);
  const EXTENSIONS = [
    ["pg_trgm", "Finds similar text"], ["pgcrypto", "Hashes and encrypts"], ["postgis", "Not in this image", "no"], ["unaccent", "Searches without accents"], ["btree_gist", "Constraints on ranges"],
  ];
</script>

<div class="space-y-8">
  <Section title="Databases">
    {#snippet actions()}{#if may && db.databases.length}<Button size="sm" variant="outline" href="{here}/import"><Download /> Import</Button><Button size="sm" variant="outline" href="{here}/database"><Plus /> Add a database</Button>{/if}{/snippet}
    {#if !db.databases.length}
      <Empty title="Nothing in it yet" icon={Database}>
        Linking an app makes a database for it. You can also copy one that runs in an app or somewhere else.
        {#snippet action()}{#if may}<Button href="{here}/import">Import a database</Button><Button variant="outline" href="{here}/database">Add an empty one</Button>{/if}{/snippet}
      </Empty>
    {:else}
      <Table columns={[{ id: "name", label: "Database" }, { id: "owner", label: "Owner" }, { id: "ext", label: "Extensions" }, { id: "size", label: "Size", align: "right" }]} data-testid="pg-databases">
        {#each db.databases as d, i (d.name)}
          <tr class="group relative">
            <Cell col="name"><a href="{here}/database-{i}" class="font-mono font-medium group-hover:text-link after:absolute after:inset-0">{d.name}</a></Cell>
            <Cell col="owner" class="font-mono">{d.owner}</Cell>
            <Cell col="ext" class="font-mono text-muted-foreground">{d.extensions.join(", ") || "none"}</Cell>
            <Cell col="size" class="whitespace-nowrap">{bytes(d.size)}</Cell>
          </tr>
        {/each}
      </Table>
    {/if}
  </Section>

  <Section title="Users">
    {#snippet actions()}{#if may}<Button size="sm" variant="outline" href="{here}/user"><Plus /> Add a user</Button>{/if}{/snippet}
    {#snippet lead()}Linked apps have theirs from the link. Add one for a person, or for something that isn't an app here.{/snippet}
    <Table columns={[{ id: "name", label: "User" }, { id: "who", label: "For" }, { id: "may", label: "May" }, { id: "n", label: "Connected", align: "right" }, { id: "pw", label: "Password", align: "right", wide: true }, { id: "do", label: "Actions", quiet: true }]} data-testid="users">
      {#each db.users as u (u.name)}
        <tr>
          <Cell col="name" class="font-mono font-medium">{u.name}</Cell>
          <Cell col="who">{u.who}</Cell>
          <Cell col="may">{u.may}</Cell>
          <Cell col="n">{u.connected}{#if u.limit}{" "}<span class="text-muted-foreground">of {u.limit}</span>{/if}</Cell>
          <Cell col="pw" class="text-muted-foreground whitespace-nowrap">{u.rotated ? timeAgo(u.rotated) : "none"}</Cell>
          <Cell col="do">{#if may && u.kind === "person"}<div class="row-actions"><Button size="sm" variant="ghost" onclick={() => toast(`${u.name} has a new password`)}>New password</Button><Button size="sm" variant="ghost" class="hover:text-destructive" onclick={() => toast(`${u.name} is removed`)}>Remove</Button></div>{/if}</Cell>
        </tr>
      {/each}
    </Table>
  </Section>
</div>

<Drawer open={!!one || item === "database"} title={one?.name ?? "Add a database"} subtitle={one ? `In ${db.name}, ${bytes(one.size)}` : `To ${db.name}`} onclose={close}>
  <div class="space-y-7">
    {#if !one}
      <div><label class="label" for="new-db">Name</label><input id="new-db" class="input font-mono" placeholder="reports" /><p class="hint">With an owner of the same name that can't sign in. Give users rights on it afterwards.</p></div>
    {:else}
      <Section title="Extensions" level={3}>
        <ul class="riveted px-4 py-1 text-sm divide-y">
          {#each EXTENSIONS as [name, about, no] (name)}
            <li class="py-2.5 flex items-center justify-between gap-4 {no ? 'opacity-60' : ''}">
              <span><span class="font-mono text-[13px]">{name}</span><span class="block text-[13px] text-muted-foreground">{about}</span></span>
              <input type="checkbox" aria-label={name} checked={one.extensions.includes(name)} disabled={!!no || !may} />
            </li>
          {/each}
        </ul>
        <p class="hint">Turning one off fails while something in the database uses it.</p>
      </Section>
      {#if may}<Setting title="Drop it">Its app is still linked. Unlink {one.owner} first.{#snippet action()}<Button size="sm" variant="outline" disabled>Drop</Button>{/snippet}</Setting>{/if}
    {/if}
  </div>
  {#snippet footer()}{#if may}<DrawerButtons cancel={here} label={one ? "Save" : "Add it"} says={one ? "Saved" : "Added"} />{/if}{/snippet}
</Drawer>

<Drawer open={item === "user"} title="Add a user" subtitle="To {db.name}" onclose={close}>
  <div class="space-y-5">
    <div><label class="label" for="user">Name</label><input id="user" class="input font-mono" placeholder="maria" bind:value={person} /></div>
    <div><label class="label" for="user-db">Database</label><select id="user-db" class="input">{#each db.databases as d}<option>{d.name}</option>{:else}<option>all</option>{/each}</select></div>
    <Choice legend="May" bind:value={rights} options={[{ id: "read", label: "Read", text: "Every table, also ones made later." }, { id: "write", label: "Read and write", text: "Change rows, but not tables. Only the owner changes those." }]} />
    <div><label class="label" for="limit">Connections, at most</label><input id="limit" class="input" type="number" value="5" /></div>
    <p class="text-[13px] text-muted-foreground border-t pt-4">The password is shown once. People connect from their own devices, on the private network.</p>
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} label="Add {person || 'the user'}" disabled={!person} says="{person} is added" />{/snippet}
</Drawer>

<Drawer open={item === "import"} title="Import a database" subtitle="Into {db.name}" onclose={close}>
  <div class="space-y-6">
    <Choice legend="From" bind:value={source} options={[{ id: "app", label: "An app here", text: "PostgreSQL in an app's own stack." }, { id: "address", label: "An address", text: "Any PostgreSQL that this node can reach, with its connection string." }]} />
    {#if source === "app"}
      <div><label class="label" for="from">Found in your apps</label><select id="from" class="input"><option>notes/production, postgres, 16.4, 1.2 GiB</option><option>wiki/staging, db, 15.8, 80 MiB</option></select></div>
    {:else}
      <div><label class="label" for="url">Connection string</label><input id="url" class="input font-mono" type="password" placeholder="postgres://user:password@host/name" /><p class="hint">Only used for this import, and not kept.</p></div>
    {/if}
    <Section title="Checks" level={3}>
      <Checks checks={[
        { status: "ok", title: `From 16.4 to ${db.version}`, detail: "Newer is fine, older isn't." },
        { status: "ok", title: "Its extensions are here too", detail: "pg_trgm" },
        { status: "ok", title: "Enough room: 1.2 GiB to copy" },
        { status: "warning", title: "Changes made while it's copied don't come along", detail: "Stop what writes to it first. The copy takes about 2 minutes." },
      ]} />
    </Section>
    <Alert kind="success">The source is only read, and stays as it is. When the copy is done and its rows are counted, you see how to switch the app over, and how to go back.</Alert>
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} label="Import" says="Importing into {db.name}" />{/snippet}
</Drawer>
