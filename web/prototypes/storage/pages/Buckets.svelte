<script lang="ts">
  // Places for files of apps, and the form that makes one
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { toast } from "$lib/toast";
  import { FolderOpen, Plus } from "lucide-svelte";
  import { KIND, destination, enc, go, may, s } from "../store.svelte";
  import Fill from "../ui/Fill.svelte";
  import Supports from "./Supports.svelte";

  let { item }: { item?: string } = $props();
  const here = "#/storage/buckets";
  let places = $derived(s.i.destinations.filter((d) => d.kind === "cluster" || d.kind === "s3"));
  let name = $state("");
  let place = $state("");
  let limit = $state<number | null>(null);
  let filled = false;
  $effect(() => { if (item !== "new") filled = false; else if (!filled) { filled = true; [name, place, limit] = ["", places[0]?.name ?? "", null]; } });
  let wrong = $derived(!name ? "" : !/^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$/.test(name) ? "3 to 63 lowercase letters, digits and dashes." : s.i.buckets.some((b) => b.name === name) ? "There is one called that." : "");
  function create() {
    s.i.buckets.push({ name, destination: place, files: [], count: 0, bytes: 0, limit: limit ? limit * 1024 ** 3 : undefined, keys: [] });
    toast(`${name} is there`);
    go(`${here}/${enc(name)}/access`);
  }
</script>

{#if s.i.buckets.length}
  <Section title="Buckets">
    {#snippet lead()}Apps use them with any S3 client. A linked app gets the address and a key of its own as secrets.{/snippet}
    {#snippet actions()}{#if may()}<Button size="sm" href="{here}/new"><Plus /> Create a bucket</Button>{/if}{/snippet}
    <Table columns={[{ id: "name", label: "Bucket" }, { id: "apps", label: "Linked apps" }, { id: "host", label: "Public at" }, { id: "count", label: "Files", align: "right" }, { id: "bytes", label: "Stored" }]} data-testid="buckets">
      {#each s.i.buckets as b (b.name)}
        {@const apps = b.keys.filter((k) => k.app)}
        <tr class="group relative">
          <Cell col="name"><a href="{here}/{enc(b.name)}" class="font-medium group-hover:text-link after:absolute after:inset-0 [overflow-wrap:anywhere]">{b.name}</a><span class="block text-[12px] font-normal text-muted-foreground">in {b.destination}</span></Cell>
          <Cell col="apps" class="[overflow-wrap:anywhere]">{#if apps.length}{apps.map((k) => k.app).join(", ")}{:else}<span class="text-muted-foreground">none</span>{/if}</Cell>
          <Cell col="host" class="[overflow-wrap:anywhere]">{#if b.host}{b.host}{:else}<span class="text-muted-foreground">private</span>{/if}</Cell>
          <Cell col="count">{b.count.toLocaleString("en")}</Cell>
          <Cell col="bytes"><Fill used={b.bytes} total={b.limit} /></Cell>
        </tr>
      {/each}
    </Table>
  </Section>
{:else}
  <Empty title="No buckets yet" icon={FolderOpen}>
    {places.length ? "A bucket holds an app's files, such as uploads, apart from its volume. Link an app and it gets the address and a key as secrets." : "Buckets are kept in outside S3 or in a cluster of your nodes. There is neither yet."}
    {#snippet action()}{#if may()}<Button href={places.length ? `${here}/new` : "#/storage/destinations/new"}><Plus /> {places.length ? "Create a bucket" : "Add outside S3"}</Button>{/if}{/snippet}
  </Empty>
{/if}

<Drawer open={may() && item === "new"} title="Create a bucket" subtitle="For files of apps" onclose={() => go(here)}>
  <form id="bucket-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); create(); }}>
    {#if !places.length}<Alert>There is no place for it yet. <a href="#/storage/destinations/new" class="text-link hover:underline">Add one</a></Alert>
    {:else}
      <div><label class="label" for="b-name">Name</label><input id="b-name" class="input font-mono" autocomplete="off" spellcheck="false" placeholder="uploads" aria-invalid={!!wrong} bind:value={name} />{#if wrong}<p class="hint text-destructive">{wrong}</p>{/if}</div>
      <Choice legend="Kept in" bind:value={place} options={places.map((d) => ({ id: d.name, label: d.name, text: `${KIND[d.kind]}. ${d.kind === "cluster" ? "Three copies, close to your apps." : "At your provider, paid there."}` }))} />
      <div><label class="label" for="b-limit">At most, in GiB</label><input id="b-limit" class="input sm:max-w-40" type="number" min="1" placeholder="no limit" bind:value={limit} /></div>
      {#if destination(place)}<Section title="What apps can do there" level={3}><Supports d={destination(place)!} apps /></Section>{/if}
    {/if}
  </form>
  {#snippet actions()}<Button variant="outline" href={here}>Cancel</Button><Button type="submit" form="bucket-form" disabled={!name || !!wrong || !place}>Create it</Button>{/snippet}
</Drawer>
