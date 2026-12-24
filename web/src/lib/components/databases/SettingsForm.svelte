<script lang="ts">
  // PostgreSQL's settings: those that are changed, and any other to add.
  // PostgreSQL itself reads each value before it's applied
  import { api, ApiError, type Check, type DatabaseChange, type DatabaseDetails, type DatabaseSettings } from "$lib/api";
  import { primary, settingChanges } from "$lib/databases";
  import { Plus, X } from "lucide-svelte";
  import Preflight from "../launch/Preflight.svelte";
  import Alert from "../ui/Alert.svelte";
  import Button from "../ui/Button.svelte";
  import Checks from "../ui/Checks.svelte";
  import Drawer from "../ui/Drawer.svelte";
  import Loading from "../ui/Loading.svelte";

  interface Props {
    db: DatabaseDetails;
    open: boolean;
    busy: boolean;
    onclose: () => void;
    change: (ask: () => Promise<DatabaseChange>, refused?: (why: string) => void) => Promise<boolean>;
  }
  let { db, open, busy, onclose, change }: Props = $props();

  let now = $state<DatabaseSettings | null>(null);
  let error = $state<string | null>(null);
  let rows = $state<{ id: number; name: string; value: string }[]>([]);
  let next = 0;
  let checks = $state<Check[]>([]);
  let checking = $state(false);
  let sending = $state(false);
  let refused = $state("");

  const row = (name = "", value = "") => ({ id: next++, name, value });
  let name = $derived(db.name);
  $effect(() => {
    if (!open) return;
    now = null;
    error = null;
    refused = "";
    sending = false;
    let stale = false;
    api.databases.settings(name, true).then(
      (s) => { if (!stale) { rows = [...s.changed.map((c) => row(c.name, c.value)), row()]; now = s; } },
      (e) => { if (!stale) error = e instanceof ApiError ? e.message : "the server didn't answer"; }
    );
    return () => (stale = true);
  });

  let known = $derived(new Map((now?.available ?? []).map((s) => [s.name, s])));
  let named = $derived(rows.map((r) => r.name.trim().toLowerCase()).filter(Boolean));
  let twice = $derived(named.find((n, i) => named.indexOf(n) !== i));
  let settings = $derived(now ? settingChanges(now.changed, rows) : {});
  let request = $derived(open && now && !twice && Object.keys(settings).length ? { node: primary(db)?.server ?? "", settings } : null);
  let ready = $derived(!!request && !checking && !busy && !sending && checks.length > 0 && !checks.some((c) => c.status === "failed"));
  let restart = $derived(checks.some((c) => c.id === "restart" && c.status === "warning"));

  async function apply() {
    if (!request || !ready) return;
    sending = true;
    refused = "";
    const { settings } = request;
    if (await change(() => api.databases.setSettings(db.name, { settings }), (why) => (refused = why))) onclose();
    sending = false;
  }
</script>

<Drawer {open} title="Change settings" subtitle="PostgreSQL's own, for {db.name}" {onclose}>
  {#if error}<Alert>Couldn't load the settings: {error}</Alert>
  {:else if !now}<Loading />
  {:else}
    <form id="settings-form" class="space-y-5" onsubmit={(e) => { e.preventDefault(); apply(); }}>
      <div class="space-y-3">
        <div class="grid grid-cols-[minmax(0,1fr)_5.5rem_2rem] sm:grid-cols-[minmax(0,1fr)_8.5rem_2rem] gap-2 text-sm font-medium"><span>Setting</span><span>Value</span></div>
        {#each rows as r (r.id)}
          {@const about = known.get(r.name.trim().toLowerCase())}
          <div>
            <div class="grid grid-cols-[minmax(0,1fr)_5.5rem_2rem] sm:grid-cols-[minmax(0,1fr)_8.5rem_2rem] gap-2 items-center">
              <input class="input font-mono" aria-label="Setting" placeholder="work_mem" list="setting-names" autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={r.name} />
              <input class="input font-mono" aria-label="Value of {r.name || 'the setting'}" placeholder={about?.preset} list={about?.options ? `options-${r.id}` : undefined} autocomplete="off" autocapitalize="off" spellcheck="false" bind:value={r.value} />
              <button type="button" class="h-8 w-8 grid place-items-center rounded-md text-muted-foreground hover:bg-muted hover:text-foreground" aria-label="Take out {r.name || 'the empty line'}" onclick={() => (rows = rows.filter((x) => x !== r))}><X class="size-4" /></button>
            </div>
            {#if about}
              <p class="hint">{about.about} {#if about.preset}Without a change: <span class="font-mono">{about.preset}</span>.{/if}</p>
              {#if about.options}<datalist id="options-{r.id}">{#each about.options as o}<option value={o}></option>{/each}</datalist>{/if}
            {/if}
          </div>
        {/each}
        <datalist id="setting-names">{#each now.available ?? [] as s (s.name)}<option value={s.name}>{s.about}</option>{/each}</datalist>
        <Button size="sm" variant="ghost" onclick={() => (rows = [...rows, row()])}><Plus /> Add another</Button>
        <p class="hint">One that you take out goes back to what Docktrine sets.</p>
      </div>
      <div data-testid="setting-checks">
        {#if request}
          <Preflight {request} check={({ settings }, signal) => api.databases.preflightSettings(db.name, { settings }, signal)} bind:checks bind:checking />
        {:else}
          <div class="mt-5 pt-5 border-t"><Checks checks={[twice ? { status: "failed", title: `${twice} is there twice` } : { status: "info", title: "Nothing changed yet" }]} /></div>
        {/if}
      </div>
      {#if refused}<Alert>{refused}</Alert>{/if}
    </form>
  {/if}
  {#snippet footer()}
    <div class="flex flex-wrap justify-end gap-2">
      <Button variant="outline" onclick={onclose}>Cancel</Button>
      <Button type="submit" form="settings-form" disabled={!ready}>{sending ? "Applying" : request && restart ? "Apply and restart" : "Apply"}</Button>
    </div>
  {/snippet}
</Drawer>
