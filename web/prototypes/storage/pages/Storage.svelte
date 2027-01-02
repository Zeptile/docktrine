<script lang="ts">
  // #/storage[/<tab>[/<item>]]: a page for what is kept where, and a tab for
  // each kind of it. A bucket and a new cluster have pages of their own.
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Loading from "$lib/components/ui/Loading.svelte";
  import PageHeader from "$lib/components/ui/PageHeader.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";
  import Tabs from "$lib/components/ui/Tabs.svelte";
  import { moment } from "$lib/databases";
  import { go, s, which } from "../store.svelte";
  import Backups from "./Backups.svelte";
  import Bucket from "./Bucket.svelte";
  import Buckets from "./Buckets.svelte";
  import Cluster from "./Cluster.svelte";
  import Destinations from "./Destinations.svelte";
  import NewCluster from "./NewCluster.svelte";
  import Overview from "./Overview.svelte";
  import Own from "./Own.svelte";
  import SqliteApps from "./SqliteApps.svelte";

  let { tab = "overview", item }: { tab?: string; item: string[] } = $props();
  const tabs = [
    { id: "overview", label: "Overview", href: "#/storage" },
    { id: "destinations", label: "Destinations", href: "#/storage/destinations" },
    { id: "backups", label: "Backups", href: "#/storage/backups" },
    { id: "docktrine", label: "Docktrine's copy", href: "#/storage/docktrine" },
    { id: "sqlite", label: "SQLite", href: "#/storage/sqlite" },
    { id: "cluster", label: "Cluster", href: "#/storage/cluster" },
    { id: "buckets", label: "Buckets", href: "#/storage/buckets" },
  ];
  let bucket = $derived(tab === "buckets" && item[0] && item[0] !== "new" ? item[0] : "");
  let here = $derived(tabs.find((t) => t.id === tab)?.href ?? "#/storage");
</script>

{#if bucket}{#key bucket}<Bucket name={bucket} tab={item[1]} item={item.slice(2)} />{/key}
{:else if tab === "cluster" && item[0] === "new"}<NewCluster />
{:else}
  <PageHeader title="Storage">Where backups, copies and files are kept, and what comes back when a machine is lost.</PageHeader>
  {#if s.i.shut}
    <Alert class="mb-6">
      <strong>Another gateway took over on {moment(s.i.shut.at)}, from {s.i.shut.from}.</strong> This one changes nothing any more: no deploys, moves or deletes. Apps that run on this machine go on.
      <div class="mt-2.5"><Button size="sm" variant="outline" href="{here}?take-over">This one is the right one</Button></div>
    </Alert>
  {/if}
  <Tabs {tabs} active={tab} label="Storage" />
  {#if which === "error"}<Alert>Couldn't load the storage: the server didn't answer.</Alert>
  {:else if which === "loading"}<Loading />
  {:else if tab === "overview"}<Overview />
  {:else if tab === "destinations"}<Destinations item={item[0]} />
  {:else if tab === "backups"}<Backups />
  {:else if tab === "docktrine"}<Own item={item[0]} />
  {:else if tab === "sqlite"}<SqliteApps />
  {:else if tab === "cluster"}<Cluster {item} />
  {:else if tab === "buckets"}<Buckets item={item[0]} />
  {:else}<Empty>There is no such tab.</Empty>{/if}
{/if}

<Drawer open={!!s.i.shut && location.hash.endsWith("?take-over") && !!here} title="Put this gateway back in charge" subtitle="Only if the other one is the mistake" onclose={() => go(here)}>
  <div class="space-y-6">
    <Alert kind="warning">The other gateway is shut out then. What was changed there since {s.i.shut ? moment(s.i.shut.at) : ""} isn't here.</Alert>
    <Steps steps={[
      { text: `Turn off the gateway at ${s.i.shut?.from}`, note: "Two at once would both stop." },
      { text: "Run this on this machine", command: "docktrine-api storage take-over" },
      { text: "Nodes that already trust only the other one need to join again", note: "The command lists them." },
    ]} />
  </div>
  {#snippet actions()}<Button variant="outline" href={here}>Close</Button>{/snippet}
</Drawer>
