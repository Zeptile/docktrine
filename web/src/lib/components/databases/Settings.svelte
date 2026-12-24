<script lang="ts">
  // The version, the machine's share, and the end
  import { api, type DatabaseChange, type DatabaseDetails } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { consumer, linked, names, version } from "$lib/databases";
  import { formatMB } from "$lib/launch";
  import Button from "../ui/Button.svelte";
  import Section from "../ui/Section.svelte";
  import Setting from "../ui/Setting.svelte";

  interface Props {
    db: DatabaseDetails;
    base: string;
    may: boolean;
    mayDestroy: boolean;
    busy: boolean;
    change: (ask: () => Promise<DatabaseChange>) => Promise<boolean>;
  }
  let { db, base, may, mayDestroy, busy, change }: Props = $props();

  async function stop() {
    const apps = linked(db).map(consumer);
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
      <Setting title="{formatMB(db.memory_mb)} of memory, {db.cpus ? `${db.cpus} ${db.cpus === 1 ? 'CPU' : 'CPUs'} at most` : 'no limit on CPUs'}">PostgreSQL's settings for memory and connections follow from it.</Setting>
    </div>
  </Section>

  {#if may || mayDestroy}
    <Section title={db.state === "stopped" ? "Start or destroy" : "Stop or destroy"}>
      <div class="space-y-3">
        {#if may}
          {#if db.state === "stopped"}
            <Setting title="Start">On the same data.{#snippet action()}<Button size="sm" variant="outline" disabled={busy} onclick={() => change(() => api.databases.start(db.name))}>Start</Button>{/snippet}</Setting>
          {:else}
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
