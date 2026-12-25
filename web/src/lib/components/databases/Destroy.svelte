<script lang="ts">
  // Also for a database that was destroyed with its data kept
  import { api, ApiError, type DatabaseChange, type DatabaseDetails } from "$lib/api";
  import { names, statusOf, usable, version } from "$lib/databases";
  import { bytes } from "$lib/format";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Choice from "../ui/Choice.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Section from "../ui/Section.svelte";
  import TypeName from "../ui/TypeName.svelte";

  interface Props {
    db: DatabaseDetails;
    open: boolean;
    // Where the drawer closes to
    close: string;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, open, close, change }: Props = $props();

  let what = $state<"keep" | "delete">("keep");
  let typed = $state("");
  let sending = $state(false);
  let refused = $state("");
  let gone = $derived(!usable(db));
  let all = $derived(gone || what === "delete");
  $effect(() => { if (open) { typed = ""; what = "keep"; refused = ""; sending = false; } });

  // What it would do, from the API. By value: db is a new one at every
  // refresh of the page, which isn't a reason to ask again
  let target = $derived(db.name);
  let shown = $derived(open);
  let again = $state(0);
  let plan = $state<Awaited<ReturnType<typeof api.databases.planDestroy>> | null>(null);
  let error = $state<string | null>(null);
  $effect(() => {
    again;
    if (!shown) return;
    const name = target, deleting = all;
    let stale = false;
    plan = null;
    error = null;
    api.databases.planDestroy(name, deleting).then(
      (p) => { if (!stale) plan = p; },
      (e) => { if (!stale) error = e instanceof ApiError ? e.message : "the server didn't answer"; }
    );
    return () => (stale = true);
  });

  let size = $derived(statusOf(db)?.health?.size_bytes);
  let data = $derived(size ? `${bytes(size)} of data` : "its data");
  const volumes = (list: string[]) => list.filter((x) => x.startsWith("volume ")).map((x) => x.slice(7)).join(", ");
  const inS3 = (x: string) => x.startsWith("snapshots in S3 ");
  const snapshots = (list: string[]) => (list.some((x) => x.startsWith("snapshots ") && !inS3(x)) ? " and its snapshots" : "");
  const others = (list: string[]) => list.filter((x) => !x.startsWith("volume ") && !x.startsWith("snapshots ")).join(", ");
  let ready = $derived(!!plan && !sending && (!all || typed === db.name));

  async function destroy() {
    if (!ready) return;
    sending = true;
    refused = "";
    const deleting = all;
    // Off the drawer first: once it's destroyed, its address is another one
    if (await change(() => api.databases.destroy(db.name, deleting), (why) => (refused = why))) location.hash = `#/databases/${encodeURIComponent(db.name)}`;
    sending = false;
  }
</script>

<Drawer {open} title={gone ? `Delete the data of ${db.name}` : `Destroy ${db.name}`} subtitle="PostgreSQL {version(db)}{size ? `, ${bytes(size)}` : ''}" onclose={() => (location.hash = close)}>
  <div class="space-y-6">
    {#if plan?.apps.length && !gone}
      <Alert kind="warning"><strong>{names(plan.apps)} still {plan.apps.length > 1 ? "use" : "uses"} it</strong> and will fail without it.</Alert>
    {/if}
    {#if !gone}
      <Choice legend="Its data" bind:value={what} options={[{ id: "keep", label: "Keep it on the node", text: "Start it again whenever you like. The name stays taken." }, { id: "delete", label: "Delete it", text: "Also its snapshots on the node. This can't be undone." }]} />
    {/if}
    {#if plan}
      <Section title="What goes, what stays" level={3}>
        <div data-testid="plan">
          <Checks checks={[
            ...(gone ? [] : [{ status: "info" as const, title: `Goes: the server on ${plan.node}`, detail: others(plan.removes) }]),
            all
              ? { status: "failed" as const, title: `Goes: ${data}${snapshots(plan.removes)}, for good`, detail: volumes(plan.removes) }
              : { status: "ok" as const, title: `Stays: ${data}${snapshots(plan.keeps)} on ${plan.node}`, detail: volumes(plan.keeps) },
            ...plan.keeps.filter(inS3).map((x) => ({ status: "ok" as const, title: "Stays: its snapshots in S3", detail: x.slice("snapshots in S3 ".length) })),
            ...(plan.apps.length ? [all
              ? { status: "failed" as const, title: `Goes: the users and secrets of ${names(plan.apps)}` }
              : { status: "ok" as const, title: `Stays: the users and secrets of ${names(plan.apps)}`, detail: "They work again once it's started." }] : []),
          ]} />
        </div>
      </Section>
    {/if}
    {#if all}<TypeName name={db.name} bind:value={typed} />{/if}
    {#if error}
      <Alert>
        <strong>It can't be {gone ? "deleted" : "destroyed"} yet:</strong> the server has to say first what would go, and it answered "{error}".
        <Button size="sm" variant="outline" class="mt-2 block" onclick={() => again++}>Ask again</Button>
      </Alert>
    {/if}
    {#if refused}<Alert>{refused}</Alert>{/if}
  </div>
  {#snippet actions()}
    <Button variant="outline" href={close}>Cancel</Button>
    <Button variant="destructive" disabled={!ready} onclick={destroy}>{gone ? "Delete the data" : all ? "Delete everything" : "Destroy, keep the data"}</Button>
  {/snippet}
</Drawer>
