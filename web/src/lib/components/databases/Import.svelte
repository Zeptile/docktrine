<script lang="ts">
  // Copying a PostgreSQL database that runs in an app, or anywhere this
  // node can reach, into the server. What it's from is only read
  import { api, ApiError, type Check, type DatabaseChange, type DatabaseContents, type DatabaseDetails, type DatabaseImportRequest, type DatabaseImportSource } from "$lib/api";
  import { consumer, innerProblem, primary } from "$lib/databases";
  import { bytes } from "$lib/format";
  import Preflight from "../launch/Preflight.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Choice from "../ui/Choice.svelte";
  import Drawer from "../ui/Drawer.svelte";

  interface Props {
    db: DatabaseDetails;
    inside: DatabaseContents;
    open: boolean;
    busy: boolean;
    onclose: () => void;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, inside, open, busy, onclose, change }: Props = $props();

  let from = $state<"app" | "address">("app");
  let sources = $state<DatabaseImportSource[] | null>(null);
  let error = $state("");
  // A row of the list below
  let picked = $state("");
  // What is typed, and what is asked about: not every letter of an address
  // is one to connect to
  let typed = $state("");
  let url = $state("");
  let name = $state("");
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  // As the API would call it
  let given = $state("");
  let sending = $state(false);
  let refused = $state("");

  let asking = 0;
  async function find(server: string) {
    const mine = ++asking;
    sources = null;
    error = "";
    try {
      const got = await api.databases.importSources(server);
      if (mine === asking) sources = got;
    } catch (e) {
      if (mine === asking) error = e instanceof ApiError ? e.message : "the server didn't answer";
    }
  }
  let server = $derived(db.name);
  $effect(() => {
    if (open) find(server);
    else {
      asking++;
      [from, picked, typed, url, name, given, refused, sending] = ["app", "", "", "", "", "", "", false];
    }
  });

  let found = $derived((sources ?? []).filter((s) => !s.error).flatMap((s) => (s.databases ?? []).map((d) => ({ ...s, ...d, id: JSON.stringify([s.app, s.environment, s.service, d.name]) }))));
  let silent = $derived((sources ?? []).filter((s) => s.error));
  let one = $derived(found.find((f) => f.id === picked) ?? found[0]);
  let wrong = $derived(name ? innerProblem(name) || (inside.databases.some((d) => d.name === name) ? `There is a database ${name} already` : "") : "");

  let body = $derived<DatabaseImportRequest | null>(
    from === "address" ? (url ? { url } : null) : one ? { app: one.app, environment: one.environment, service: one.service, source_database: one.name } : null,
  );
  // node is for the words of the checks
  let request = $derived(open && body && !wrong ? { node: primary(db)?.server ?? "", body: { ...body, ...(name ? { database: name } : {}) } } : null);
  let ready = $derived(!!request && !checking && !busy && !sending && checks.length > 0 && !checks.some((c) => c.status === "failed") && (from === "app" || url === typed.trim()));

  async function ask({ body }: { body: DatabaseImportRequest }, signal: AbortSignal) {
    const plan = await api.databases.preflightImport(db.name, body, signal);
    given = plan.database;
    return plan;
  }

  async function start() {
    if (!ready || !request) return;
    const { body } = request;
    sending = true;
    refused = "";
    if (await change(() => api.databases.import(db.name, body), (why) => (refused = why))) onclose();
    sending = false;
  }
</script>

<Drawer {open} title="Import a database" subtitle="Into {db.name}" {onclose}>
  <form id="import-form" class="space-y-6" onsubmit={(e) => { e.preventDefault(); start(); }}>
    <Choice legend="From" bind:value={from} options={[
      { id: "app", label: "An app here", text: "PostgreSQL in an app's own stack." },
      { id: "address", label: "An address", text: "Any PostgreSQL that this node can reach, with its connection string." },
    ]} />
    {#if from === "app"}
      <div>
        <label class="label" for="import-from">Found in your apps</label>
        <select id="import-from" class="input" value={one?.id ?? ""} onchange={(e) => (picked = e.currentTarget.value)} disabled={!one}>
          {#if !one}<option value="">{sources ? "No PostgreSQL that you may read" : error ? "Couldn't look" : "Looking…"}</option>{/if}
          {#each found as f (f.id)}<option value={f.id}>{[consumer(f), f.service, f.name, f.version, bytes(f.size_bytes)].filter(Boolean).join(", ")}</option>{/each}
        </select>
        {#if error}<p class="hint text-destructive">{error}</p>
        {:else if sources && !one && !silent.length}<p class="hint">It has to be running, and it takes the permission to open a shell in the app.</p>{/if}
        {#each silent as s (consumer(s) + s.service)}<p class="hint text-warning">{[consumer(s), s.service].filter(Boolean).join(", ")}: {s.error}</p>{/each}
      </div>
    {:else}
      <div>
        <label class="label" for="import-url">Connection string</label>
        <input id="import-url" class="input font-mono" type="password" placeholder="postgres://user:password@host/name" autocomplete="off" autocapitalize="off" spellcheck="false" aria-describedby="import-url-hint"
          bind:value={typed} onchange={() => (url = typed.trim())} oninput={(e) => { if ((e as unknown as InputEvent).inputType === "insertFromPaste") url = e.currentTarget.value.trim(); }} />
        <p class="hint" id="import-url-hint">Kept encrypted until the import is done, then deleted.</p>
      </div>
    {/if}
    <div>
      <label class="label" for="import-name">Name of the copy</label>
      <input id="import-name" class="input font-mono" placeholder={given || (from === "app" ? one?.app : "") || "its name there"} autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={name} aria-invalid={!!wrong} aria-describedby="import-name-hint" />
      <p class="hint {wrong ? 'text-destructive' : ''}" id="import-name-hint">{wrong || (from === "app" ? "With the app's name, linking the app takes this one." : "An app is linked to it by this name.")}</p>
    </div>
    <div data-testid="checks">
      <Preflight {request} check={ask} bind:checks bind:checking />
    </div>
    <Alert kind="success">The source is only read, and stays as it is. When the copy is done and its rows are counted, you see how to switch the app over, and how to go back.</Alert>
    {#if refused}<Alert>{refused}</Alert>{/if}
  </form>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="import-form" disabled={!ready}>{sending ? "Starting…" : "Import"}</Button>
    </div>
  {/snippet}
</Drawer>
