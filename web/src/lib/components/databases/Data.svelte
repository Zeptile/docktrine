<script lang="ts">
  // What's inside the server: its databases with their extensions, and who
  // may sign in. Asked of PostgreSQL itself, so it has to run
  import { api, ApiError, type DatabaseChange, type DatabaseContents, type DatabaseDetails } from "$lib/api";
  import { mayWords } from "$lib/databases";
  import { bytes, timeAgo } from "$lib/format";
  import { Database, Download, Plus } from "lucide-svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Loading from "../ui/Loading.svelte";
  import Section from "../ui/Section.svelte";
  import Table from "../ui/Table.svelte";
  import Import from "./Import.svelte";
  import InnerDatabase from "./InnerDatabase.svelte";
  import UserForm from "./UserForm.svelte";
  import UserView from "./UserView.svelte";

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

  let here = $derived(`${base}/data`);
  const close = () => (location.hash = here);

  let inside = $state<DatabaseContents | null>(null);
  let error = $state<string | null>(null);
  let asking = 0;
  async function load(name: string) {
    const mine = ++asking;
    try {
      const got = await api.databases.contents(name);
      if (mine !== asking) return;
      inside = got;
      error = null;
    } catch (e) {
      if (mine === asking) error = e instanceof ApiError ? e.message : "the server didn't answer";
    }
  }
  // Again when an operation is done: linking makes a database and a user
  let name = $derived(db.name);
  let done = $derived(`${db.state} ${db.operations[0]?.id} ${db.operations[0]?.finished_at}`);
  let runs = $derived(db.state === "running");
  $effect(() => {
    done;
    if (runs) load(name);
  });

  let one = $derived(item?.startsWith("database/") ? inside?.databases.find((d) => `database/${d.name}` === item) : undefined);
  // Copied from an app that isn't linked to the copy yet
  let waiting = $derived((inside?.databases ?? []).filter((d) => d.imported?.app && !d.linked));
  let user = $derived(item?.startsWith("user/") ? inside?.users.find((u) => `user/${u.name}` === item) : undefined);
</script>

{#if !runs}
  <Empty title="{db.name} doesn't run" icon={Database}>Its databases and users show once it does.</Empty>
{:else if !inside}
  {#if error}<Alert>Couldn't look into {db.name}: {error}</Alert>{:else}<Loading />{/if}
{:else}
  <div class="space-y-8">
    {#if error}<Alert>Couldn't look into {db.name} again: {error}</Alert>{/if}
    <Section title="Databases">
      {#snippet actions()}{#if may && inside?.databases.length}<Button size="sm" variant="outline" href={busy ? undefined : `${here}/import`} disabled={busy}><Download /> Import</Button><Button size="sm" variant="outline" href={busy ? undefined : `${here}/add-database`} disabled={busy}><Plus /> Add a database</Button>{/if}{/snippet}
      {#if !inside.databases.length}
        <Empty title="Nothing in it yet" icon={Database}>
          Linking an app makes a database for it. You can also copy one that runs in an app or somewhere else.
          {#snippet action()}{#if may}<Button href={busy ? undefined : `${here}/import`} disabled={busy}>Import a database</Button><Button variant="outline" href={busy ? undefined : `${here}/add-database`} disabled={busy}>Add an empty one</Button>{/if}{/snippet}
        </Empty>
      {:else}
        {#each waiting as d (d.name)}
          <Alert kind="success" class="mb-4"><span class="font-mono">{d.name}</span> is copied from {d.imported!.from}, which isn't linked to it yet. <a class="text-link hover:underline underline-offset-2" href="{here}/database/{encodeURIComponent(d.name)}">Switch it over</a></Alert>
        {/each}
        <Table columns={[{ id: "name", label: "Database" }, { id: "app", label: "App" }, { id: "ext", label: "Extensions" }, { id: "size", label: "Size", align: "right" }]} data-testid="pg-databases">
          {#each inside.databases as d (d.name)}
            <tr class="group relative">
              <Cell col="name"><a href="{here}/database/{encodeURIComponent(d.name)}" class="font-mono font-medium group-hover:text-link after:absolute after:inset-0">{d.name}</a></Cell>
              <Cell col="app" class={d.linked ? "" : "text-muted-foreground"}>{!d.ours ? "made in the console" : d.app ? (d.linked ? d.app : `${d.app}, unlinked`) : d.imported ? `copy of ${d.imported.from}` : "none"}</Cell>
              <Cell col="ext" class="font-mono text-muted-foreground">{d.extensions.filter((x) => x !== "plpgsql").join(", ") || "none"}</Cell>
              <Cell col="size" class="whitespace-nowrap">{bytes(d.size_bytes)}</Cell>
            </tr>
          {/each}
        </Table>
      {/if}
    </Section>

    <Section title="Users">
      {#snippet actions()}{#if may && inside?.databases.some((d) => d.ours)}<Button size="sm" variant="outline" href={busy ? undefined : `${here}/add-user`} disabled={busy}><Plus /> Add a user</Button>{/if}{/snippet}
      {#snippet lead()}Linked apps have theirs from the link. Add one for a person, or for something that isn't an app here.{/snippet}
      {#if !inside.users.length}
        <Empty>{inside.databases.length ? "Nobody yet." : "Nobody yet. A user is for one database, so add that first."}</Empty>
      {:else}
        <Table columns={[{ id: "name", label: "User" }, { id: "who", label: "For" }, { id: "may", label: "May" }, { id: "n", label: "Connected", align: "right" }, { id: "pw", label: "Password", align: "right", wide: true }]} data-testid="users">
          {#each inside.users as u (u.name)}
            <tr class="group relative">
              <Cell col="name"><a href="{here}/user/{encodeURIComponent(u.name)}" class="font-mono font-medium group-hover:text-link after:absolute after:inset-0">{u.name}</a></Cell>
              <Cell col="who">{u.kind === "app" ? u.app || "an app" : u.kind === "person" ? "a person" : "made in the console"}</Cell>
              <Cell col="may">{mayWords(u)}</Cell>
              <Cell col="n">{u.connections}{#if u.limit}{" "}<span class="text-muted-foreground">of {u.limit}</span>{/if}</Cell>
              <Cell col="pw" class="text-muted-foreground whitespace-nowrap">{u.password_at ? timeAgo(u.password_at) : u.kind === "person" ? "none yet" : "unknown"}</Cell>
            </tr>
          {/each}
        </Table>
      {/if}
    </Section>
  </div>

  {#if may}<Import {db} {inside} open={item === "import"} {busy} onclose={close} {change} />{/if}
  <InnerDatabase {db} {inside} {one} adding={may && item === "add-database"} {may} {mayDestroy} {busy} onclose={close} onchange={() => load(name)} {change} />
  {#if may}<UserForm {db} {inside} open={item === "add-user"} {busy} onclose={close} onchange={() => load(name)} />{/if}
  <UserView {db} {base} {inside} {user} {may} {busy} onclose={close} onchange={() => load(name)} />
{/if}
