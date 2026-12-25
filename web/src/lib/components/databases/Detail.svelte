<script lang="ts">
  // One database. Over the tabs: its name, what's wrong with it and what's
  // being done to it, so those are seen from every tab. In them: everything
  // else, each in one place.
  import { onMount } from "svelte";
  import { api, ApiError, type DatabaseChange, type DatabaseDetails } from "$lib/api";
  import { confirmAction } from "$lib/confirm";
  import { consumer, names, primary, replicas, sentence, summary, usable, version, what, type Action } from "$lib/databases";
  import { can } from "$lib/session";
  import { toast } from "$lib/toast";
  import { Archive, Link, Play } from "lucide-svelte";
  import LogsPanel from "../LogsPanel.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Empty from "../ui/Empty.svelte";
  import Loading from "../ui/Loading.svelte";
  import PageHeader from "../ui/PageHeader.svelte";
  import Progress from "../ui/Progress.svelte";
  import Tabs from "../ui/Tabs.svelte";
  import { lamp } from "../ui/state";
  import Changes from "./Changes.svelte";
  import Data from "./Data.svelte";
  import Destroy from "./Destroy.svelte";
  import Monitoring from "./Monitoring.svelte";
  import Overview from "./Overview.svelte";
  import Replicas from "./Replicas.svelte";
  import Settings from "./Settings.svelte";
  import Snapshots from "./Snapshots.svelte";

  let { name, tab = "overview", item }: { name: string; tab?: string; item?: string } = $props();

  // xterm is big; load it only for the console
  const loadConsole = () => import("../Console.svelte");

  let db = $state<DatabaseDetails | null>(null);
  let error = $state<string | null>(null);
  let missing = $state(false);

  let base = $derived(`#/databases/${encodeURIComponent(name)}`);
  let on = $derived({ database: name, server: db ? primary(db)?.server : undefined });
  let may = $derived($can("databases.manage", on));
  let mayConsole = $derived($can("databases.console", on));
  let mayDestroy = $derived($can("databases.destroy", on));
  let s = $derived(db ? summary(db) : null);
  let node = $derived(db ? primary(db)?.server : undefined);

  // The tabs have to stay in reach: what is red, up to three of them, and
  // the rest on demand. One alone takes as much room as the button for it
  let every = $state(false);
  let shown = $derived.by(() => {
    const all = s?.problems ?? [];
    const first = all.filter((p, i) => p.kind === "error" || i < 3);
    return every || all.length - first.length < 2 ? all : first;
  });

  // Whose logs are shown: 0 is the primary
  let logsOf = $state(0);
  let copies = $derived(db ? replicas(db) : []);

  let left = false;
  let timer: ReturnType<typeof setTimeout> | undefined;
  let asking = 0;
  async function load() {
    clearTimeout(timer);
    const mine = ++asking;
    const running = s?.running?.id;
    const taking = db?.snapshots.running?.id;
    try {
      const now = await api.databases.get(name);
      // Asked again meanwhile, after a change: this may be from before it
      if (left || mine !== asking) return;
      db = now;
      error = null;
      // One that failed is over the tabs
      if (taking && now.snapshots.last?.id === taking) toast(`The snapshot of ${name} ${now.snapshots.last.target === "s3" ? "is in S3" : "is taken"}`);
      const done = running && now.operations.find((o) => o.id === running && o.finished_at);
      if (done && done.status === "succeeded") {
        const app = done.params.app ? consumer({ app: done.params.app, environment: done.params.environment ?? "" }) : "";
        toast(done.kind === "link" ? `${app} is linked. It has the secret from its next deploy` : app ? what(done) : `${name}: ${what(done)[0].toLowerCase()}${what(done).slice(1)}`);
      }
    } catch (e) {
      if (left || mine !== asking) return;
      if (e instanceof ApiError && e.status === 404) {
        if (db) {
          toast(`${name} is gone`);
          location.hash = "#/databases";
          return;
        }
        missing = true;
      }
      error = e instanceof ApiError ? e.message : "the server didn't answer";
    }
    timer = setTimeout(poll, s?.running || db?.snapshots.running ? 1500 : 15_000);
  }
  function poll() {
    if (document.hidden) timer = setTimeout(poll, 2000);
    else load();
  }

  onMount(() => {
    load();
    return () => { left = true; clearTimeout(timer); };
  });

  // Every change goes through here: true once it's begun, or done. A drawer
  // shows itself why it's refused
  async function change(ask: () => Promise<DatabaseChange>, refused = (why: string) => toast(why, "error")): Promise<boolean> {
    try {
      const { operation } = await ask();
      if (operation && db) db = { ...db, operations: [operation, ...db.operations] };
      load();
      return true;
    } catch (e) {
      refused(e instanceof ApiError ? e.message : "Couldn't do that: the server didn't answer");
      load();
      return false;
    }
  }

  async function snapshot() {
    try {
      const running = await api.databases.snapshot(name);
      if (db) db = { ...db, snapshots: { ...db.snapshots, running } };
    } catch (e) {
      toast(e instanceof ApiError ? e.message : "Couldn't take a snapshot: the server didn't answer", "error");
    }
    load();
  }

  let testing = $state(false);
  async function testS3() {
    if (testing) return;
    testing = true;
    try {
      await api.databases.testS3(name);
      toast(`S3 works: ${node} wrote, read and deleted a small file`);
    } catch (e) {
      toast(e instanceof ApiError ? sentence(e.message) : "Couldn't test it: the server didn't answer", "error");
    }
    testing = false;
    load();
  }

  async function act(a: Action) {
    if (a.to === "test-s3") await testS3();
    else if (a.to === "start") await change(() => api.databases.start(name));
    else if (await confirmAction({ title: `Remove ${name} from the list?`, message: "It couldn't be created, and nothing of it is left on the node. Its log goes too.", confirmLabel: "Remove it", danger: true })) {
      await change(() => api.databases.destroy(name, true));
    }
  }
  const href = (a: Action) => (a.to.startsWith("#/") ? a.to : a.to === "new" ? `#/databases/new/${encodeURIComponent(name)}` : ["start", "remove", "test-s3"].includes(a.to) ? undefined : `${base}/${a.to}`);
  const allowed = (a: Action) => !a.needs || (a.needs === "databases.manage" ? may : mayDestroy);

  let tabs = $derived([
    { id: "overview", label: "Overview", href: base },
    { id: "data", label: "Data and users", href: `${base}/data` },
    { id: "snapshots", label: "Snapshots", href: `${base}/snapshots` },
    { id: "replicas", label: "Replicas", href: `${base}/replicas`, count: copies.length },
    { id: "monitoring", label: "Monitoring", href: `${base}/monitoring` },
    { id: "settings", label: "Settings", href: `${base}/settings` },
    { id: "logs", label: "Logs", href: `${base}/logs` },
    ...(mayConsole ? [{ id: "console", label: "Console", href: `${base}/console` }] : []),
  ]);
</script>

{#if !db || !s}
  <PageHeader title={name} back={{ href: "#/databases", label: "Databases" }} />
  {#if missing}<Alert>There is no database {name}, or you can't see it.</Alert>
  {:else if error}<Alert>Couldn't load {name}: {error}</Alert>
  {:else}<Loading />{/if}
{:else}
  <PageHeader title={db.name} back={{ href: "#/databases", label: "Databases" }}>
    {#snippet light()}<span class="light {lamp[s.level]}" title={s.text}></span>{/snippet}
    PostgreSQL {version(db)}{#if node}{" "}on {node}{/if}{#if copies.length}, with {copies.length === 1 ? "a replica" : `${copies.length} replicas`} on {names(copies.map((r) => r.server))}{/if}.
    {#snippet actions()}
      {#if may && db && usable(db)}
        {@const off = !!s.running || db.state !== "running" || s.level === "bad"}
        {@const taking = !!db.snapshots.running}
        <Button variant="outline" disabled={off || taking || db.snapshots.targets.some((t) => t.kind === "node" && t.state === "paused")} onclick={snapshot}><Archive /> {taking ? "Taking a snapshot…" : "Take a snapshot"}</Button>
        <Button href={off ? undefined : `${base}/overview/link`} disabled={off}><Link /> Link an app</Button>
      {/if}
    {/snippet}
  </PageHeader>

  {#if error || s.problems.length || s.running}
    <div class="space-y-3 mb-6">
      {#if error}<Alert>Couldn't load {name} again: {error}</Alert>{/if}
      {#if s.running}<Progress running={s.running} log="{base}/overview/op-{s.running.id}" />{/if}
      {#each shown as p (p.title)}
        {@const actions = p.actions.filter((a) => allowed(a) && a.to !== tab)}
        <Alert kind={p.kind}>
          <div data-testid="problem">
            <strong>{p.title}</strong> {p.text}
            {#if actions.length}
              <div class="flex flex-wrap gap-2 mt-2.5">
                {#each actions as a (a.label)}
                  <Button size="sm" variant="outline" disabled={a.to === "test-s3" && testing} href={href(a)} onclick={href(a) ? undefined : () => act(a)}>{#if a.to === "start"}<Play />{/if}{a.to === "test-s3" && testing ? "Testing…" : a.label}</Button>
                {/each}
              </div>
            {/if}
          </div>
        </Alert>
      {/each}
      {#if shown.length < s.problems.length}<Button size="sm" variant="ghost" onclick={() => (every = true)}>Show {s.problems.length - shown.length} more problems</Button>{/if}
    </div>
  {/if}

  {#if !usable(db)}
    <!-- Nothing runs, so there is nothing to put in tabs -->
    <Changes {db} {base} {item} />
  {:else}
    <Tabs {tabs} active={tab} label={db.name} />
    {#if tab === "overview"}<Overview {db} {base} {item} {may} busy={!!s.running} {change} />
    {:else if tab === "data"}<Data {db} {base} {item} {may} {mayDestroy} busy={!!s.running} {change} />
    {:else if tab === "snapshots"}<Snapshots {db} {base} {item} {may} {mayDestroy} busy={!!s.running} {change} changed={load} />
    {:else if tab === "replicas"}<Replicas {db} {base} {item} {may} {mayDestroy} busy={!!s.running} {change} />
    {:else if tab === "monitoring"}<Monitoring {db} {base} {item} {may} changed={load} />
    {:else if tab === "settings"}<Settings {db} {base} {item} {may} {mayDestroy} busy={!!s.running} {change} />
    {:else if tab === "logs"}
      {@const of = copies.find((r) => r.number === logsOf)}
      {#if copies.length}
        <div class="mb-4 max-w-xs">
          <label class="label" for="logs-of">Logs of</label>
          <select id="logs-of" class="input" bind:value={logsOf}>
            <option value={0}>the primary, on {node}</option>
            {#each copies as r (r.number)}<option value={r.number}>the replica on {r.server}</option>{/each}
          </select>
        </div>
      {/if}
      {#key `${db.state} ${of?.number}`}<LogsPanel read={(opts, onChunk) => api.databases.logs(name, { ...opts, instance: of?.number }, onChunk)} />{/key}
      <p class="hint">PostgreSQL writes the statements that failed in it, whole. From a terminal: <code>docktrine db logs {db.name}{of ? ` --replica ${of.server}` : ""}</code></p>
    {:else if tab === "console" && mayConsole}
      {#if db.state !== "running"}
        <Empty>The console opens once {db.name} runs.</Empty>
      {:else}
        <Alert kind="warning" class="mb-4">You are <code>postgres</code> here, the superuser: you can read and change every app's data.</Alert>
        {#await loadConsole()}
          <Loading label="Loading the terminal" />
        {:then module}
          <module.default target={{ database: name }} label="psql on {db.name}, {node}" class="h-[34rem]" />
        {/await}
        <p class="hint">The console ends when you leave this tab, and after 30 minutes without input. From a terminal: <code>docktrine db console {db.name}</code></p>
      {/if}
    {:else}<Empty>There is no such tab.</Empty>{/if}
  {/if}
  {#if mayDestroy}
    <Destroy {db} open={tab === "settings" && item === "destroy" && !s.running} close={usable(db) ? `${base}/settings` : base} {change} />
  {/if}
{/if}
