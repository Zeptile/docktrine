<script lang="ts">
  // Links an app's environment, or every preview of an app
  import { api, ApiError, type AppSummary, type DatabaseChange, type DatabaseDetails } from "$lib/api";
  import { consumer, replicas } from "$lib/databases";
  import { can } from "$lib/session";
  import { toast } from "$lib/toast";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Drawer from "../ui/Drawer.svelte";

  interface Props {
    db: DatabaseDetails;
    open: boolean;
    busy: boolean;
    onclose: () => void;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, open, busy, onclose, change }: Props = $props();

  let apps = $state<AppSummary[] | null>(null);
  let error = $state<string | null>(null);
  let app = $state("");
  let dbname = $state("");
  let secret = $state("");
  let reads = $state(false);
  let readSecret = $state("");
  let sending = $state(false);
  let refused = $state("");

  $effect(() => {
    if (!open) return;
    app = dbname = secret = readSecret = refused = "";
    reads = false;
    sending = false;
    api.apps.list().then((list) => { apps = list; error = null; }, (e) => (error = e instanceof ApiError ? e.message : "the server didn't answer"));
  });

  // Linking deploys nothing, but sets a secret there
  const mayLink = (app: string, env: string, server?: string) => $can("apps.deploy", { app, env, server }) && $can("secrets.write", { app, env, server });
  let taken = $derived(new Set(db.links.filter((l) => ["linked", "linking", "approved"].includes(l.state)).map(consumer)));
  let environments = $derived(
    (apps ?? []).map((a) => a.environment).filter((e) => !e.is_preview && mayLink(e.app, e.name, e.server)).map((e) => `${e.app}/${e.name}`).filter((c) => !taken.has(c)).sort()
  );
  let previews = $derived(
    [...new Set((apps ?? []).map((a) => a.environment.app))].filter((a) => mayLink(a, "preview")).map((a) => `${a}/preview`).filter((c) => !taken.has(c)).sort()
  );
  let chosen = $derived(app || environments[0] || previews[0] || "");
  let name = $derived(chosen.split("/")[0]);
  let preview = $derived(chosen.endsWith("/preview"));
  const READS = "DATABASE_RO_URL";
  // Linked before: its data is still there, under this name
  let before = $derived(db.links.find((l) => consumer(l) === chosen && l.dbname));

  async function link() {
    if (!chosen || sending) return;
    sending = true;
    refused = "";
    const [a, environment] = chosen.split("/");
    const ok = await change(() => api.databases.link(db.name, { app: a, environment, dbname: preview || before ? undefined : dbname.trim() || undefined, secret: secret.trim() || undefined, replicas_secret: reads ? readSecret.trim() || before?.replicas_secret || READS : undefined }), (why) => (refused = why));
    sending = false;
    if (!ok) return;
    onclose();
    if (preview) toast(`Previews of ${a} get a database from their next deploy`);
  }
</script>

<Drawer {open} title="Link an app" subtitle="To {db.name}" {onclose}>
  <form id="link-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); link(); }}>
    {#if error}<Alert>Couldn't load the apps: {error}</Alert>{/if}
    <div>
      <label class="label" for="link-app">App and environment</label>
      <select id="link-app" class="input" value={chosen} onchange={(e) => (app = e.currentTarget.value)} disabled={!chosen}>
        {#if !chosen}<option value="">{apps ? "No app left that you may link" : "Loading…"}</option>{/if}
        {#each environments as c}<option value={c}>{c}</option>{/each}
        {#if previews.length}
          <optgroup label="Every preview of an app">{#each previews as c}<option value={c}>{c}</option>{/each}</optgroup>
        {/if}
      </select>
      {#if apps && !chosen}<p class="hint">It takes deploying the app and setting its secrets. One that isn't deployed yet asks for the link itself, with the lines below.</p>{/if}
    </div>
    <div>
      <label class="label" for="dbname">Its database</label>
      {#if preview}
        <p class="text-sm">One for each preview, deleted with it.</p>
      {:else if before}
        <input id="dbname" class="input font-mono" value={before.dbname} disabled />
        <p class="hint">It was linked before, and its data is still there.</p>
      {:else}
        <input id="dbname" class="input font-mono" placeholder={name} autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={dbname} />
        <p class="hint">Made if it isn't there, with a user that owns it and can't see the others.</p>
      {/if}
    </div>
    <div>
      <label class="label" for="secret">Secret for the connection string</label>
      <input id="secret" class="input font-mono" placeholder={before?.secret ?? "DATABASE_URL"} autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={secret} />
      <p class="hint">Docktrine sets it and changes it with the password. The app has it from its next deploy.</p>
    </div>
    <div class="space-y-3">
      <label class="flex items-start gap-2.5 text-sm {replicas(db).length ? '' : 'opacity-60'}">
        <input type="checkbox" class="mt-1" bind:checked={reads} disabled={!replicas(db).length} />
        <span>Also one for reading from replicas<span class="block text-[13px] text-muted-foreground">{replicas(db).length ? "What it reads there can be a moment old." : `${db.name} has no replicas.`}</span></span>
      </label>
      {#if reads}
        <div>
          <label class="label" for="read-secret">Secret for reading</label>
          <input id="read-secret" class="input font-mono" placeholder={before?.replicas_secret || READS} autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={readSecret} />
        </div>
      {/if}
    </div>
    {#if !db.hostname}<Alert kind="warning">{db.name} restarts for this first link, to be on the private network.</Alert>{/if}
    <p class="text-[13px] text-muted-foreground border-t pt-4">Or in the app's <code>docktrine.yaml</code>: <code>databases: [&#123; name: {db.name} &#125;]</code></p>
    {#if refused}<Alert>{refused}</Alert>{/if}
  </form>
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="link-form" disabled={!chosen || sending || busy}>Link {chosen || "it"}</Button>
    </div>
  {/snippet}
</Drawer>
