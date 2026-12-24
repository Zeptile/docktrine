<script lang="ts">
  // The version, the machine's share, PostgreSQL's own settings, and the end
  import Alert from "$lib/components/ui/Alert.svelte";
  import Button from "$lib/components/ui/Button.svelte";
  import Cell from "$lib/components/ui/Cell.svelte";
  import Drawer from "$lib/components/ui/Drawer.svelte";
  import Empty from "$lib/components/ui/Empty.svelte";
  import Section from "$lib/components/ui/Section.svelte";
  import Segments from "$lib/components/ui/Segments.svelte";
  import Setting from "$lib/components/ui/Setting.svelte";
  import Table from "$lib/components/ui/Table.svelte";
  import { bytes } from "$lib/format";
  import { confirmAction } from "$lib/confirm";
  import { toast } from "$lib/toast";
  import { Plus, X } from "lucide-svelte";
  import { primary, replicas, type Db } from "../data";
  import Checks from "$lib/components/ui/Checks.svelte";
  import DrawerButtons from "../parts/DrawerButtons.svelte";
  import Steps from "$lib/components/ui/Steps.svelte";

  let { db, base, item, may }: { db: Db; base: string; item?: string; may: boolean } = $props();
  let here = $derived(`${base}/settings`);
  const close = () => (location.hash = here);
  let failed = $derived(db.ops.find((o) => o.what.startsWith("Upgrade") && o.level === "bad"));
  let memory = $state("");
  $effect(() => { memory = db.memory; });

  // The form: what's set now, and one to add
  let edited = $state<{ name: string; value: string }[]>([]);
  $effect(() => { if (item === "edit") edited = [...db.settings.map(({ name, value }) => ({ name, value })), { name: "", value: "" }]; });
  const RESTARTS = ["max_connections", "shared_buffers", "max_worker_processes"];
  const OURS = ["archive_mode", "archive_command", "listen_addresses", "wal_level", "port"];
  let changes = $derived(edited.filter((e) => e.name && db.settings.find((s) => s.name === e.name)?.value !== e.value));
  let ours = $derived(edited.find((e) => OURS.includes(e.name)));
  let restart = $derived(changes.filter((e) => RESTARTS.includes(e.name)));

  async function stop() {
    if (await confirmAction({ title: `Stop ${db.name}?`, message: `${db.links.length ? `${db.links.map((l) => l.app).join(", ")} can't use it until it's started again.` : "No app uses it."} The data stays, and no snapshots are taken while it's stopped.`, confirmLabel: "Stop it", danger: true })) toast(`Stopping ${db.name}`);
  }
</script>

<div class="space-y-8">
  <Section title="Server">
    <div class="space-y-3">
      <Setting title="PostgreSQL {db.version}">
        {#snippet badge()}{#if db.upgrade}<span class="rounded border border-warning/50 px-1.5 text-[11px] font-normal text-warning">{db.upgrade} is out</span>{/if}{/snippet}
        {#if db.upgrade}{db.upgrade} fixes bugs and security holes. {#if failed}The last try, 50 minutes ago, went back to {db.version}: <a class="text-link hover:underline" href="{base}/overview/op-{failed.id}">see why</a>.{/if}{:else}The newest of {db.version.split(".")[0]}, checked today.{/if}
        {#snippet action()}{#if may && db.upgrade}<Button size="sm" variant="outline" href="{here}/upgrade">Upgrade</Button>{/if}{/snippet}
      </Setting>
      <Setting title="{db.memory} of memory, {db.cpus === 1 ? '1 CPU' : `${db.cpus} CPUs`} at most">
        PostgreSQL's settings for memory and connections follow from it, but for what you changed below.
        {#snippet action()}{#if may}<Button size="sm" variant="outline" href="{here}/size">Change</Button>{/if}{/snippet}
      </Setting>
    </div>
  </Section>

  <Section title="Changed settings">
    {#snippet actions()}{#if may}<Button size="sm" variant="outline" href="{here}/edit">Change settings</Button>{/if}{/snippet}
    {#if db.settings.length}
      <Table columns={[{ id: "name", label: "Setting" }, { id: "value", label: "Value" }, { id: "preset", label: "Without it" }, { id: "about", label: "What it does", wide: true }]} data-testid="pg-settings">
        {#each db.settings as s (s.name)}
          <tr><Cell col="name" class="font-mono font-medium">{s.name}</Cell><Cell col="value" class="font-mono">{s.value}</Cell><Cell col="preset" class="font-mono text-muted-foreground">{s.preset}</Cell><Cell col="about" class="text-muted-foreground">{s.about}</Cell></tr>
        {/each}
      </Table>
    {:else}<Empty>None: everything is as Docktrine sets it for {db.memory} of memory.</Empty>{/if}
  </Section>

  {#if may}
    <Section title="Stop or destroy">
      <div class="space-y-3">
        <Setting title="Restart">Apps can't connect for a few seconds.{#snippet action()}<Button size="sm" variant="outline" onclick={() => toast(`Restarting ${db.name}`)}>Restart</Button>{/snippet}</Setting>
        <Setting title="Stop">Until you start it again. The data stays.{#snippet action()}<Button size="sm" variant="outline" onclick={stop}>Stop</Button>{/snippet}</Setting>
        <Setting title="Destroy">Removes the server. You choose whether its data goes too.{#snippet action()}<Button size="sm" variant="outline" class="hover:text-destructive" href="{here}/destroy">Destroy</Button>{/snippet}</Setting>
      </div>
    </Section>
  {/if}
</div>

<Drawer open={item === "upgrade"} title="Upgrade to {db.upgrade ?? db.version}" subtitle="{db.name}, from {db.version}" onclose={close}>
  <div class="space-y-6">
    {#if failed}<Alert kind="warning">The last try failed: {failed.message}</Alert>{/if}
    <Section title="What happens" level={3}>
      <Steps steps={[
        { text: `${db.upgrade} is tried on an empty server`, note: "With this database's settings and memory." },
        { text: "A snapshot is taken" },
        ...(replicas(db).length ? [{ text: `The replica on ${replicas(db)[0].node} is upgraded first` }] : []),
        { text: `${db.name} stops, and starts with ${db.upgrade} on the same data`, note: "Apps can't connect for about 10 seconds." },
        { text: "It's checked", note: `If it doesn't answer within 2 minutes, ${db.version} comes back by itself.` },
      ]} />
    </Section>
    <Section title="Checks" level={3}>
      <Checks checks={[{ status: "ok", title: `From ${db.version} to ${db.upgrade} is a minor upgrade: the data stays as it is` }, { status: "ok", title: "The same Debian release, so indexes stay right" }, { status: "ok", title: "Enough room for the snapshot and the new version" }, { status: "info", title: "Another major version isn't possible yet", detail: "For 18, create a new database and import this one." }]} />
    </Section>
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} label="Upgrade to {db.upgrade}" says="Upgrading {db.name}" />{/snippet}
</Drawer>

<Drawer open={item === "size"} title="Memory and CPUs" subtitle={db.name} onclose={close}>
  <div class="space-y-6">
    <div><span class="label" id="mem">Memory</span><Segments labelledby="mem" bind:value={memory} options={["512 MB", "1 GB", "2 GB", "4 GB", "8 GB"].map((id) => ({ id, label: id }))} /></div>
    <div><label class="label" for="cpu">CPUs, at most</label><input id="cpu" class="input" type="number" value={db.cpus} /></div>
    <Section title="Checks" level={3}><Checks checks={[{ status: memory === "8 GB" ? "failed" : "ok", title: memory === "8 GB" ? `Not enough memory: ${primary(db)?.node} has 5.2 GiB free` : `Enough memory on ${db.instances.map((i) => i.node).join(", ")}` }, { status: "info", title: "It restarts", detail: "Apps can't connect for a few seconds." }]} /></Section>
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} disabled={memory === db.memory || memory === "8 GB"} label="Change and restart" says="Changing {db.name}" />{/snippet}
</Drawer>

<Drawer open={item === "edit"} title="Change settings" subtitle="PostgreSQL's own, for {db.name}" onclose={close}>
  <div class="space-y-6">
    <div class="space-y-2">
      <div class="grid grid-cols-[minmax(0,1fr)_7.5rem_2rem] gap-2 text-sm font-medium"><span>Setting</span><span>Value</span></div>
      {#each edited as e, i}
        <div class="grid grid-cols-[minmax(0,1fr)_7.5rem_2rem] gap-2 items-center">
          <input class="input font-mono" aria-label="Setting" placeholder="shared_buffers" list="names" bind:value={e.name} />
          <input class="input font-mono" aria-label="Value of {e.name || 'the setting'}" bind:value={e.value} />
          <button class="h-8 w-8 grid place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Back to the default: {e.name || 'empty'}" onclick={() => (edited = edited.filter((_, j) => j !== i))}><X class="size-4" /></button>
        </div>
      {/each}
      <datalist id="names"><option>shared_buffers</option><option>effective_cache_size</option><option>statement_timeout</option><option>max_worker_processes</option></datalist>
      <Button size="sm" variant="ghost" onclick={() => (edited = [...edited, { name: "", value: "" }])}><Plus /> Add another</Button>
    </div>
    <Section title="Checks" level={3}>
      <div data-testid="setting-checks">
        <Checks checks={[
          ...(ours ? [{ status: "failed" as const, title: `${ours.name} is Docktrine's own`, detail: "Snapshots and replicas depend on it." }] : []),
          changes.length ? { status: "ok", title: `${changes.length} changed: ${changes.map((c) => c.name).join(", ")}` } : { status: "info", title: "Nothing changed yet" },
          ...(restart.length ? [{ status: "warning" as const, title: `${restart.map((r) => r.name).join(", ")} needs a restart`, detail: "Tried on an empty server first. If PostgreSQL then doesn't start, the old settings come back." }] : changes.length ? [{ status: "ok" as const, title: "Applied without a restart" }] : []),
        ]} />
      </div>
    </Section>
  </div>
  {#snippet footer()}<DrawerButtons cancel={here} disabled={!changes.length || !!ours} label={restart.length ? "Apply and restart" : "Apply"} says="Settings changed" />{/snippet}
</Drawer>
