<script lang="ts">
  // Also for a database that was destroyed with its data kept
  import Alert from "$lib/components/ui/Alert.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import { bytes } from "$lib/format";
  import { primary, usable, type Db } from "../data";
  import Checks from "$lib/components/ui/Checks.svelte";
  import Choice from "$lib/components/ui/Choice.svelte";
  import DrawerButtons from "../parts/DrawerButtons.svelte";
  import TypeName from "$lib/components/ui/TypeName.svelte";

  let { db, open, close }: { db: Db; open: boolean; close: string } = $props();
  let what = $state<"keep" | "delete">("keep");
  let typed = $state("");
  let gone = $derived(!usable(db));
  let all = $derived(gone || what === "delete");
  $effect(() => { if (open) { typed = ""; what = "keep"; } });
</script>

<Drawer {open} title={gone ? `Delete the data of ${db.name}` : `Destroy ${db.name}`} subtitle="PostgreSQL {db.version}, {bytes(db.size)}" onclose={() => (location.hash = close)}>
  <div class="space-y-6">
    {#if !gone}
      {#if db.links.length}<Alert kind="warning"><strong>{db.links.filter((l) => l.connections).map((l) => l.app).join(" and ") || db.links[0].app} still use{db.links.filter((l) => l.connections).length > 1 ? "" : "s"} it</strong> and will fail without it.</Alert>{/if}
      <Choice legend="Its data" bind:value={what} options={[{ id: "keep", label: "Keep it on the node", text: "Start it again whenever you like. The name stays taken." }, { id: "delete", label: "Delete it", text: "Also its snapshots on the node. This can't be undone." }]} />
    {/if}
    <Section title="What goes, what stays" level={3}>
      <Checks checks={[
        ...(gone ? [] : [{ status: "info" as const, title: `Goes: the server on ${db.instances.map((i) => i.node).join(", ")}, its names, and the apps' secrets` }]),
        all ? { status: "failed", title: `Goes: ${bytes(db.size)} of data${db.targets.length ? ", and the snapshots on the node" : ""}` } : { status: "ok", title: `Stays: ${bytes(db.size)} of data and its snapshots on ${primary(db)?.node}` },
        ...(db.targets.some((t) => t.id === "s3") ? [{ status: "ok" as const, title: "Stays: the snapshots in S3", detail: "They can be restored into a new database with the key you saved." }] : []),
      ]} />
    </Section>
    {#if all}<TypeName name={db.name} bind:value={typed} />{/if}
  </div>
  {#snippet footer()}<DrawerButtons cancel={close} danger disabled={all && typed !== db.name} label={all ? "Delete everything" : "Destroy, keep the data"} says="Destroying {db.name}" />{/snippet}
</Drawer>
