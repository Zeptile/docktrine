<script lang="ts">
  // The version, the machine's share, PostgreSQL's own settings, and the end
  import { api, ApiError, type DatabaseChange, type DatabaseDetails, type DatabaseSettings } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { consumer, linked, names, version } from "$lib/databases";
  import { formatMB } from "$lib/launch";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Cell from "../ui/Cell.svelte";
  import Empty from "../ui/Empty.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";
  import Table from "../ui/Table.svelte";
  import SettingsForm from "./SettingsForm.svelte";
  import SizeForm from "./SizeForm.svelte";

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

  let here = $derived(`${base}/settings`);
  const close = () => (location.hash = here);
  let runs = $derived(db.state === "running");
  let off = $derived(busy || !runs);

  let settings = $state<DatabaseSettings | null>(null);
  let error = $state<string | null>(null);
  let name = $derived(db.name);
  // Again when an operation is done, as it may have changed them
  let done = $derived(`${db.state} ${db.operations[0]?.id} ${db.operations[0]?.finished_at}`);
  $effect(() => {
    done;
    let stale = false;
    api.databases.settings(name).then(
      (s) => { if (!stale) { settings = s; error = null; } },
      (e) => { if (!stale) error = e instanceof ApiError ? e.message : "the server didn't answer"; }
    );
    return () => (stale = true);
  });

  let apps = $derived(linked(db).map(consumer));
  async function restart() {
    if (await confirmAction({
      title: `Restart ${db.name}?`, confirmLabel: "Restart it",
      message: `Every connection is cut, and ${apps.length ? names(apps) : "people"} can't connect for a few seconds. The data stays.`,
    })) change(() => api.databases.restart(db.name));
  }
  async function stop() {
    if (await confirmAction({
      title: `Stop ${db.name}?`, confirmLabel: "Stop it", danger: true,
      message: `${apps.length ? `${names(apps)} can't use it until it's started again.` : "No app uses it."} The data stays, and it stays stopped when its node restarts.`,
    })) change(() => api.databases.stop(db.name));
  }
</script>

<div class="space-y-8">
  <Section title="Server">
    <div class="space-y-3">
      <Setting title="PostgreSQL {version(db)}">Docktrine can't move a database to another major version yet.</Setting>
      <Setting title="{formatMB(db.memory_mb)} of memory, {db.cpus ? `${db.cpus} ${db.cpus === 1 ? 'CPU' : 'CPUs'} at most` : 'no limit on CPUs'}">
        PostgreSQL's settings for memory and connections follow from it, but for what you changed below.
        {#snippet action()}{#if may}<Button size="sm" variant="outline" href={off ? undefined : `${here}/size`} disabled={off}>Change</Button>{/if}{/snippet}
      </Setting>
    </div>
  </Section>

  <Section title="Changed settings">
    {#snippet actions()}{#if may}<Button size="sm" variant="outline" href={off ? undefined : `${here}/edit`} disabled={off}>Change settings</Button>{/if}{/snippet}
    {#if error}<Alert>Couldn't load the settings: {error}</Alert>
    {:else if settings?.changed.length}
      <Table columns={[{ id: "name", label: "Setting" }, { id: "value", label: "Value" }, { id: "preset", label: "Without it" }, { id: "about", label: "What it does", wide: true }]} data-testid="pg-settings">
        {#each settings.changed as s (s.name)}
          <tr>
            <Cell col="name" class="font-mono font-medium">{s.name}</Cell>
            <Cell col="value" class="font-mono break-all">{s.value || "empty"}</Cell>
            <Cell col="preset" class="font-mono text-muted-foreground">{s.preset}</Cell>
            <Cell col="about" class="text-muted-foreground">{s.about}</Cell>
          </tr>
        {/each}
      </Table>
    {:else if settings}<Empty>None: everything is as Docktrine sets it for {formatMB(db.memory_mb)} of memory.</Empty>{/if}
  </Section>

  {#if may || mayDestroy}
    <Section title={db.state === "stopped" ? "Start or destroy" : "Restart, stop or destroy"}>
      <div class="space-y-3">
        {#if may}
          {#if db.state === "stopped"}
            <Setting title="Start">On the same data.{#snippet action()}<Button size="sm" variant="outline" disabled={busy} onclick={() => change(() => api.databases.start(db.name))}>Start</Button>{/snippet}</Setting>
          {:else}
            <Setting title="Restart">Apps can't connect for a few seconds.{#snippet action()}<Button size="sm" variant="outline" disabled={busy} onclick={restart}>Restart</Button>{/snippet}</Setting>
            <Setting title="Stop">Until you start it again. The data stays.{#snippet action()}<Button size="sm" variant="outline" disabled={busy} onclick={stop}>Stop</Button>{/snippet}</Setting>
          {/if}
        {/if}
        {#if mayDestroy}
          <Setting title="Destroy">Removes the server. You choose whether its data goes too.{#snippet action()}<Button size="sm" variant="outline" class="hover:text-destructive" href={busy ? undefined : `${base}/settings/destroy`} disabled={busy}>Destroy</Button>{/snippet}</Setting>
        {/if}
      </div>
    </Section>
  {/if}
</div>

{#if may}
  <SizeForm {db} open={item === "size" && runs} {busy} onclose={close} {change} />
  <SettingsForm {db} open={item === "edit" && runs} {busy} onclose={close} {change} />
{/if}
